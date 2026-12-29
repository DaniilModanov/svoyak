package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseProxies(t *testing.T) {
	t.Parallel()
	got, err := parseProxies("127.0.0.0/8, ::1,,172.17.0.1")
	want := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("172.17.0.1/32"),
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("parseProxies = %v, %v, want %v", got, err, want)
	}
	// Not nil: an empty list means nobody is trusted, not the default.
	if got, err := parseProxies(""); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list = %#v, %v", got, err)
	}
	if _, err := parseProxies("localhost"); err == nil {
		t.Error("a host name was accepted")
	}
}

func TestInside(t *testing.T) {
	t.Parallel()
	const static = "../../web/static" // a real folder: files are compared, not names
	for _, c := range []struct {
		dir, path string
		want      bool
	}{
		{static, static, true},
		{static, static + "/x/saves", true},
		{static, "../../web", false},
		{static, static + "-saves", false},
		{static, "/saves", false},
		{".", "saves", true},
	} {
		if got := inside(c.dir, c.path); got != c.want {
			t.Errorf("inside(%q, %q) = %v", c.dir, c.path, got)
		}
	}
}

// TestInsideThroughLinks: neither a link nor another case of letters hides
// that the folder is the public one.
func TestInsideThroughLinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	static, link := filepath.Join(dir, "static"), filepath.Join(dir, "link")
	if err := os.Mkdir(static, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(static, link); err != nil {
		t.Skipf("ссылки создать нельзя: %v", err)
	}
	for _, c := range [][2]string{
		{static, link},
		{static, filepath.Join(link, "new", "saves")},
		{link, filepath.Join(static, "saves")},
	} {
		if !inside(c[0], c[1]) {
			t.Errorf("inside(%q, %q) = false", c[0], c[1])
		}
	}
	upper := filepath.Join(dir, "STATIC")
	_, err := os.Stat(upper)
	if got, want := inside(static, filepath.Join(upper, "saves")), err == nil; got != want {
		t.Errorf("another case: inside = %v, want %v on this disk", got, want)
	}
}

func TestDisplayURL(t *testing.T) {
	t.Parallel()
	const local = "http://localhost:8080"
	tests := []struct {
		addr string
		want string
	}{
		{":8080", local},
		{"0.0.0.0:8080", local},
		{"[::]:8080", local},
		{"127.0.0.1:18089", "http://127.0.0.1:18089"},
		{"192.168.1.5:9000", "http://192.168.1.5:9000"},
		{"[::1]:9000", "http://[::1]:9000"},
		{"example.local:80", "http://example.local:80"},
	}
	for _, tt := range tests {
		if got := displayURL(fakeAddr(tt.addr)); got != tt.want {
			t.Errorf("displayURL(%q) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

type fakeAddr string

func (fakeAddr) Network() string  { return "tcp" }
func (a fakeAddr) String() string { return string(a) }
