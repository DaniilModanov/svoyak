package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadHostKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const key = "abcde-fghjk"
	for _, c := range []struct {
		name, path, stdin, want string
		err                     error
	}{
		{name: "no key wanted", stdin: key},
		{name: "stdin", path: "-", stdin: key + "\n", want: key},
		{name: "file", path: file("key", key+"\r\n"), want: key},
		{name: "empty stdin", path: "-", err: errNoHostKey},
		{name: "empty file", path: file("empty", " \n"), err: errNoHostKey},
		{name: "no file", path: filepath.Join(dir, "none"), err: fs.ErrNotExist},
	} {
		got, err := readHostKey(c.path, strings.NewReader(c.stdin))
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, %v, want %q, %v", c.name, got, err, c.want, c.err)
		}
	}
}
