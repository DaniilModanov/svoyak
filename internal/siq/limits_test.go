package siq

import (
	"archive/zip"
	"bytes"
	"hash/crc32"
	"strings"
	"testing"
)

const tinyContent = `<package name="p"><rounds><round name="r"><themes><theme name="t"><questions>` +
	`<question price="1"><params><param name="question" type="content"><item>?</item></param></params>` +
	`<right><answer>!</answer></right></question></questions></theme></themes></round></rounds></package>`

func readWith(t *testing.T, data []byte, lim Limits) error {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = newArchive(zr, lim)
	return err
}

func TestArchiveLimits(t *testing.T) {
	t.Parallel()
	data := buildZip(t, []byte(tinyContent)) // media files are 3–6 bytes
	n := uint64(len(tinyContent))
	cases := []struct {
		name string
		lim  Limits
		want string // "" = accepted
	}{
		{"fits", Limits{ContentXML: n, File: n, Total: 1 << 20}, ""},
		{"content.xml too big", Limits{ContentXML: n - 1, File: n, Total: 1 << 20}, contentName},
		{"file too big", Limits{ContentXML: n, File: 5, Total: 1 << 20}, "limit 5"},
		{"total too big", Limits{ContentXML: n, File: n, Total: n + 5}, "unpacks to over"},
	}
	for _, c := range cases {
		err := readWith(t, data, c.lim)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want it to mention %q", c.name, err, c.want)
		}
	}
}

// TestArchiveSizeCannotLie relies on archive/zip refusing to read more than
// the declared size: a bomb that declares a tiny content.xml cannot make us
// unpack more.
func TestArchiveSizeCannotLie(t *testing.T) {
	t.Parallel()
	content := []byte(tinyContent)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               contentName,
		Method:             zip.Store,
		CRC32:              crc32.ChecksumIEEE(content),
		CompressedSize64:   uint64(len(content)),
		UncompressedSize64: 10, // lie
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := readWith(t, buf.Bytes(), DefaultLimits()); err == nil {
		t.Fatal("archive with a lying size was accepted")
	}
}
