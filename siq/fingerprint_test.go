package siq

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// openPack writes a pack with one media file and opens it from disk.
func openPack(t *testing.T, content, media string) *Archive {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, file := range [][2]string{{contentName, content}, {"Images/a.png", media}} {
		w, err := zw.Create(file[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(file[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "p.siq")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

// TestFingerprint: a game may go on only with the very pack it began with.
func TestFingerprint(t *testing.T) {
	t.Parallel()
	const content, media = `<package name="p"/>`, "png"
	want := openPack(t, content, media).Fingerprint()
	if got := openPack(t, content, media).Fingerprint(); got != want {
		t.Errorf("the same pack: %s, want %s", got, want)
	}
	for name, a := range map[string]*Archive{
		"another text":  openPack(t, `<package name="q"/>`, media),
		"another image": openPack(t, content, "gif"),
	} {
		if a.Fingerprint() == want {
			t.Errorf("%s: the same fingerprint", name)
		}
	}
}
