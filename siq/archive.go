package siq

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// Archive is an opened .siq file: parsed content plus access to media.
type Archive struct {
	Package *Package

	zr    *zip.Reader
	close func() error
	media map[string]*zip.File // key: unescaped path, e.g. "Images/кот.png"
}

// Open opens and parses a .siq file from disk.
func Open(path string) (*Archive, error) {
	rc, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("siq: open %s: %w", path, err)
	}
	a, err := newArchive(&rc.Reader)
	if err != nil {
		rc.Close()
		return nil, err
	}
	a.close = rc.Close
	return a, nil
}

// Read parses a .siq archive from an io.ReaderAt (e.g. an uploaded file).
func Read(r io.ReaderAt, size int64) (*Archive, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("siq: %w", err)
	}
	return newArchive(zr)
}

func (a *Archive) Close() error {
	if a.close != nil {
		return a.close()
	}
	return nil
}

func newArchive(zr *zip.Reader) (*Archive, error) {
	a := &Archive{zr: zr, media: make(map[string]*zip.File, len(zr.File))}
	var content *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Name == "content.xml" {
			content = f
			continue
		}
		name := f.Name
		if u, err := url.PathUnescape(name); err == nil {
			name = u
		}
		a.media[name] = f
	}
	if content == nil {
		return nil, fmt.Errorf("siq: content.xml not found")
	}
	rc, err := content.Open()
	if err != nil {
		return nil, fmt.Errorf("siq: content.xml: %w", err)
	}
	defer rc.Close()
	pkg, err := Parse(rc)
	if err != nil {
		return nil, err
	}
	a.Package = pkg
	return a, nil
}

// Parse decodes content.xml.
func Parse(r io.Reader) (*Package, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("siq: read content.xml: %w", err)
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // UTF-8 BOM
	var p Package
	if err := xml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("siq: parse content.xml: %w", err)
	}
	p.normalize()
	return &p, nil
}

// normalize repairs malformed values that would otherwise break the game.
func (p *Package) normalize() {
	for ri := range p.Rounds {
		for ti := range p.Rounds[ri].Themes {
			for qi := range p.Rounds[ri].Themes[ti].Questions {
				q := &p.Rounds[ri].Themes[ti].Questions[qi]
				for pi := range q.Params {
					if ns := q.Params[pi].NumberSet; ns != nil {
						ns.normalize()
					}
				}
			}
		}
	}
}

// LogoPath returns the archive path of the package logo ("" if none).
func (p *Package) LogoPath() string {
	if !strings.HasPrefix(p.Logo, "@") {
		return ""
	}
	return "Images/" + p.Logo[1:]
}

// Media finds a media file by its logical path (e.g. Item.MediaPath()).
func (a *Archive) Media(path string) (*zip.File, bool) {
	f, ok := a.media[path]
	return f, ok
}

// OpenMedia opens a referenced item's media for reading.
func (a *Archive) OpenMedia(it Item) (io.ReadCloser, error) {
	p := it.MediaPath()
	if p == "" {
		return nil, fmt.Errorf("siq: item is not a media reference")
	}
	f, ok := a.media[p]
	if !ok {
		return nil, fmt.Errorf("siq: media %q not found in archive", p)
	}
	return f.Open()
}

// MissingMedia lists media references (and logo) absent from the archive.
func (a *Archive) MissingMedia() []string {
	var missing []string
	check := func(p string) {
		if p != "" {
			if _, ok := a.media[p]; !ok {
				missing = append(missing, p)
			}
		}
	}
	check(a.Package.LogoPath())
	a.Package.Walk(func(r *Round, t *Theme, q *Question, it *Item) {
		check(it.MediaPath())
	})
	return missing
}

// Walk visits every content item (question and answer params) in the package.
func (p *Package) Walk(fn func(r *Round, t *Theme, q *Question, it *Item)) {
	for ri := range p.Rounds {
		r := &p.Rounds[ri]
		for ti := range r.Themes {
			t := &r.Themes[ti]
			for qi := range t.Questions {
				q := &t.Questions[qi]
				for pi := range q.Params {
					for ii := range q.Params[pi].Items {
						fn(r, t, q, &q.Params[pi].Items[ii])
					}
				}
			}
		}
	}
}
