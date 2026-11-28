package siq

import (
	"archive/zip"
	"bytes"
	"io"
	"path/filepath"
	"testing"
)

// Run longer locally with:
//
//	go test ./siq -run '^$' -fuzz FuzzParse -fuzztime 1m
//	go test ./siq -run '^$' -fuzz FuzzRead -fuzztime 1m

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
<question price="0"><params><param name="question"><item>?</item></param></params><right><answer>!</answer></right></question>
</questions></theme></themes></round>
</rounds></package>`

// exampleContent returns content.xml of every package in game_examples.
func exampleContent(tb testing.TB) [][]byte {
	tb.Helper()
	files, _ := filepath.Glob("../game_examples/*.siq")
	var out [][]byte
	for _, f := range files {
		zr, err := zip.OpenReader(f)
		if err != nil {
			tb.Fatalf("%s: %v", f, err)
		}
		for _, zf := range zr.File {
			if zf.Name != "content.xml" {
				continue
			}
			rc, err := zf.Open()
			if err != nil {
				tb.Fatal(err)
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				tb.Fatal(err)
			}
			out = append(out, data)
		}
		zr.Close()
	}
	return out
}

// buildZip packs content.xml and a couple of media files into a .siq.
func buildZip(tb testing.TB, content []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{
		"content.xml":                   content,
		"Images/a.png":                  []byte("\x89PNG"),
		"Audio/b.mp3":                   []byte("ID3"),
		"Images/%D0%BA%D0%BE%D1%82.png": []byte("кот"),
	} {
		w, err := zw.Create(name)
		if err != nil {
			tb.Fatal(err)
		}
		w.Write(data)
	}
	if err := zw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

// exercise calls every accessor that game and server use on a parsed package.
func exercise(p *Package) {
	_ = p.Validate()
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
	p.Walk(func(_ *Round, _ *Theme, _ *Question, it *Item) {
		_ = it.Kind()
		_ = it.Dur()
		_ = it.MediaPath()
		_ = MediaFolder(it.Kind())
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
		p, err := Parse(bytes.NewReader(data))
		if err != nil {
			return
		}
		exercise(p)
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
		a, err := Read(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		defer a.Close()
		exercise(a.Package)
		_ = a.MissingMedia()
		a.Package.Walk(func(_ *Round, _ *Theme, _ *Question, it *Item) {
			rc, err := a.OpenMedia(*it)
			if err != nil {
				return
			}
			io.Copy(io.Discard, io.LimitReader(rc, 1<<20))
			rc.Close()
		})
	})
}
