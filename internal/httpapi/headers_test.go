package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func newHeadersServer(t *testing.T) *Server {
	t.Helper()
	s, err := New(&Options{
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
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody))
	return w.Result().Header
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	s := newHeadersServer(t)
	cases := []struct {
		target, csp string
	}{
		{"/", appCSP},
		{"/room/abc", appCSP}, // SPA fallback to index.html
		{packsPath, ""},
		// Error responses from the media route carry the sandbox too.
		{"/api/rooms/nope/media?p=x.html", mediaCSP},
	}
	for _, c := range cases {
		h := get(t, s, c.target)
		if got := h.Get("X-Content-Type-Options"); got != noSniff {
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

func TestMediaServedSandboxed(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{})
	room := createRoom(t, ts.URL)
	code, header := fetch(t, ts.URL+memberLogoURL(t, s, room))
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got := header.Get("Content-Security-Policy"); got != mediaCSP {
		t.Fatalf("Content-Security-Policy = %q, want %q", got, mediaCSP)
	}
	if got := header.Get("X-Content-Type-Options"); got != noSniff {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	// A refreshed page must not download the picture of the question again.
	if got := header.Get("Cache-Control"); !strings.Contains(got, "immutable") || !strings.Contains(got, "private") {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestMediaCSPSandboxesScripts(t *testing.T) {
	t.Parallel()
	// The sandbox must not grant allow-same-origin: that would let a pack's
	// HTML read the client's localStorage.
	// frame-ancestors is left out: against a sandboxed (opaque-origin) document
	// 'self' may not match the client, which would block the question iframe.
	if !strings.HasPrefix(mediaCSP, "sandbox") ||
		strings.Contains(mediaCSP, "allow-same-origin") ||
		strings.Contains(mediaCSP, "frame-ancestors") {
		t.Fatalf("mediaCSP = %q", mediaCSP)
	}
}
