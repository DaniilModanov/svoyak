package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func newHeadersServer(t *testing.T) *Server {
	t.Helper()
	s, err := New(Options{
		PacksDir:  t.TempDir(),
		UploadDir: t.TempDir(),
		Static:    fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, s *Server, target string) http.Header {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w.Result().Header
}

func TestSecurityHeaders(t *testing.T) {
	s := newHeadersServer(t)
	cases := []struct {
		target, csp string
	}{
		{"/", appCSP},
		{"/room/abc", appCSP}, // SPA fallback to index.html
		{"/api/packs", ""},
		// Error responses from the media route carry the sandbox too.
		{"/api/rooms/nope/media?p=x.html", mediaCSP},
	}
	for _, c := range cases {
		h := get(t, s, c.target)
		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q", c.target, got)
		}
		if got := h.Get("Referrer-Policy"); got != "same-origin" {
			t.Errorf("%s: Referrer-Policy = %q", c.target, got)
		}
		if got := h.Get("Content-Security-Policy"); got != c.csp {
			t.Errorf("%s: Content-Security-Policy = %q, want %q", c.target, got, c.csp)
		}
	}
}

func TestMediaCSPSandboxesScripts(t *testing.T) {
	// The sandbox must not grant allow-same-origin: that would let a pack's
	// HTML read the client's localStorage.
	if !strings.HasPrefix(mediaCSP, "sandbox") || strings.Contains(mediaCSP, "allow-same-origin") {
		t.Fatalf("mediaCSP = %q", mediaCSP)
	}
}
