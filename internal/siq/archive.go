package siq

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// contentName is the archive entry that describes the package.
const contentName = "content.xml"

var (
	errNoContent = errors.New("siq: content.xml not found")
	errNotMedia  = errors.New("siq: item is not a media reference")
)

// LimitError reports an archive that unpacks to more than Limits allow.
type LimitError string

func (e LimitError) Error() string { return string(e) }

// MediaNotFoundError is the path of a media file missing from the archive.
type MediaNotFoundError string

func (e MediaNotFoundError) Error() string {
	return fmt.Sprintf("siq: media %q not found in archive", string(e))
}

// Limits bound what an archive may unpack to. Sizes are the ones declared
// in the zip directory; archive/zip refuses to read past a declared size, so
// a zip bomb cannot lie its way around them.
type Limits struct {
	ContentXML uint64 // content.xml
	File       uint64 // any single media file
	Total      uint64 // all files together
}

// DefaultLimits fit real packs: content.xml is rarely over a megabyte, and
// the biggest packs with video are a few hundred megabytes unpacked.
func DefaultLimits() Limits {
	return Limits{ContentXML: 16 << 20, File: 256 << 20, Total: 1 << 30}
}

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
	a, err := newArchive(&rc.Reader, DefaultLimits())
	if err != nil {
		return nil, errors.Join(err, rc.Close())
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
	return newArchive(zr, DefaultLimits())
}

// Close closes the underlying file, if Open opened one.
func (a *Archive) Close() error {
	if a.close != nil {
		return a.close()
	}
	return nil
}

// Fingerprint tells this pack from any other, also from an edited one. It
// reads only the zip directory, which has a checksum of every file.
func (a *Archive) Fingerprint() string {
	var list []byte
	for _, f := range a.zr.File {
		list = fmt.Appendf(list, "%q %d %d\n", f.Name, f.CRC32, f.UncompressedSize64)
	}
	sum := sha256.Sum256(list)
	return hex.EncodeToString(sum[:])
}

func newArchive(zr *zip.Reader, lim Limits) (*Archive, error) {
	a := &Archive{zr: zr, media: make(map[string]*zip.File, len(zr.File))}
	var content *zip.File
	var total uint64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		size := f.UncompressedSize64
		if size > lim.File {
			return nil, LimitError(fmt.Sprintf("siq: %s: %d bytes unpacked, limit %d", f.Name, size, lim.File))
		}
		if total += size; total > lim.Total {
			return nil, LimitError(fmt.Sprintf("siq: archive unpacks to over %d bytes", lim.Total))
		}
		if f.Name == contentName {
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
		return nil, errNoContent
	}
	if content.UncompressedSize64 > lim.ContentXML {
		return nil, LimitError(fmt.Sprintf("siq: content.xml: %d bytes, limit %d",
			content.UncompressedSize64, lim.ContentXML))
	}
	pkg, err := parseEntry(content)
	if err != nil {
		return nil, err
	}
	a.Package = pkg
	return a, nil
}

func parseEntry(content *zip.File) (*Package, error) {
	rc, err := content.Open()
	if err != nil {
		return nil, fmt.Errorf("siq: content.xml: %w", err)
	}
	pkg, err := Parse(rc)
	err = errors.Join(err, rc.Close())
	if err != nil {
		return nil, err
	}
	return pkg, nil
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
		return nil, errNotMedia
	}
	f, ok := a.media[p]
	if !ok {
		return nil, MediaNotFoundError(p)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("siq: open media %q: %w", p, err)
	}
	return rc, nil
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
	a.Package.Walk(func(_ *Round, _ *Theme, _ *Question, it *Item) {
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
