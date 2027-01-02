package siq

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"testing"

	"svoyak/internal/entity"
)

// Run longer locally with:
//
//	go test ./internal/siq -run '^$' -fuzz FuzzParse -fuzztime 1m
//	go test ./internal/siq -run '^$' -fuzz FuzzRead -fuzztime 1m

const minimalXML = `<?xml version="1.0" encoding="utf-8"?>
<package name="p" version="5" logo="@logo.png"><rounds>
<round name="r"><themes><theme name="t"><questions>
<question price="100"><params><param name="question" type="content">
<item>текст</item><item type="image" isRef="True">a.png</item>
<item type="audio" isRef="True" duration="00:00:05">b.mp3</item>
</param></params><right><answer>да</answer></right></question>
<question price="200" type="secret"><params>
<param name="price" type="numberSet"><numberSet minimum="300" maximum="100" step="-1"/></param>
<param name="selectionMode">any</param>
</params><right><answer>нет</answer></right></question>
</questions></theme></themes></round>
<round name="Финал" type="final"><themes><theme name="f"><questions>
<question price="0"><params><param name="question"><item>?</item></param></params>
<right><answer>!</answer></right></question>
</questions></theme></themes></round>
</rounds></package>`

// exampleContent returns content.xml of every package in game_examples.
func exampleContent(tb testing.TB) [][]byte {
	tb.Helper()
	files := examplePacks(tb)
	out := make([][]byte, 0, len(files))
	for _, f := range files {
		zr, err := zip.OpenReader(f)
		if err != nil {
			tb.Fatalf("%s: %v", f, err)
		}
		data, err := fs.ReadFile(zr, contentName)
		err = errors.Join(err, zr.Close())
		if err != nil {
			tb.Fatalf("%s: %v", f, err)
		}
		out = append(out, data)
	}
	return out
}

// examplePacks lists the packages in game_examples (none on a fresh clone).
func examplePacks(tb testing.TB) []string {
	tb.Helper()
	files, err := filepath.Glob("../../game_examples/*.siq")
	if err != nil {
		tb.Fatal(err)
	}
	return files
}

// buildZip packs content.xml and a couple of media files into a .siq.
func buildZip(tb testing.TB, content []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{
		contentName:                     content,
		"Images/a.png":                  []byte("\x89PNG"),
		"Audio/b.mp3":                   []byte("ID3"),
		"Images/%D0%BA%D0%BE%D1%82.png": []byte("кот"),
	} {
		w, err := zw.Create(name)
		if err != nil {
			tb.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			tb.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

// exerciseSeek reads the last bytes of a media file and then the first ones.
func exerciseSeek(t *testing.T, a *Archive, path string) {
	t.Helper()
	r, err := a.MediaReader(t.Context(), path, nil)
	if err != nil {
		return
	}
	for _, whence := range []int{io.SeekEnd, io.SeekStart} {
		size, err := r.Seek(0, whence)
		if err != nil {
			t.Fatal(err)
		}
		if size > 1<<20 {
			break // too slow for fuzzing
		}
		if _, err := r.Seek(max(size-4, 0), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if _, err := io.CopyN(io.Discard, r, 4); err != nil {
			t.Logf("read media: %v", err)
		}
	}
	if err := r.Close(); err != nil {
		t.Logf("close media: %v", err)
	}
}

// exercise calls every accessor that game and server use on a parsed package.
func exercise(t *testing.T, p *entity.Package) {
	t.Helper()
	if err := p.Validate(); err != nil && err.Error() == "" {
		t.Error("validation error without a message")
	}
	_ = p.LogoPath()
	for ri := range p.Rounds {
		rd := &p.Rounds[ri]
		_ = rd.IsFinal()
		for ti := range rd.Themes {
			for qi := range rd.Themes[ti].Questions {
				q := &rd.Themes[ti].Questions[qi]
				_ = q.Kind()
				_ = q.Body()
				_ = q.AnswerContent()
				_ = q.Param("price")
			}
		}
	}
	p.Walk(func(_ *entity.Round, _ *entity.Theme, _ *entity.Question, it *entity.Item) {
		_ = it.Kind()
		_ = it.Dur()
		_ = it.MediaPath()
		_ = entity.MediaFolder(it.Kind())
	})
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(minimalXML))
	f.Add([]byte("\xef\xbb\xbf" + minimalXML))
	f.Add([]byte(`<package><rounds><round type="final"/></rounds></package>`))
	f.Add([]byte(""))
	for _, c := range exampleContent(f) {
		f.Add(c)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		t.Parallel()
		p, err := Parse(bytes.NewReader(data))
		if err != nil {
			return
		}
		exercise(t, p)
	})
}

func FuzzRead(f *testing.F) {
	f.Add(buildZip(f, []byte(minimalXML)))
	f.Add(buildZip(f, []byte("not xml")))
	f.Add([]byte("PK\x05\x06" + string(make([]byte, 18)))) // empty zip
	for _, c := range exampleContent(f) {
		f.Add(buildZip(f, c))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		t.Parallel()
		a, err := Read(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		exercise(t, a.Package)
		_ = a.MissingMedia()
		a.Package.Walk(func(_ *entity.Round, _ *entity.Theme, _ *entity.Question, it *entity.Item) {
			rc, err := a.OpenMedia(*it)
			if err != nil {
				return
			}
			// A corrupt entry fails to read; it just must not panic.
			if _, err := io.Copy(io.Discard, io.LimitReader(rc, 1<<20)); err != nil {
				t.Logf("read media: %v", err)
			}
			if err := rc.Close(); err != nil {
				t.Logf("close media: %v", err)
			}
			exerciseSeek(t, a, it.MediaPath())
		})
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
