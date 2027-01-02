package httpapi

import "net/http"

// appCSP guards the web client. Pack content may point at external images,
// audio, video and HTML pages, so those load from any http(s) origin; scripts,
// styles and API calls stay same-origin. The client sets a few style=""
// attributes, hence style-src-attr.
const appCSP = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self'; style-src-attr 'unsafe-inline'; " +
	"img-src 'self' data: http: https:; " +
	"media-src 'self' http: https:; " +
	"frame-src 'self' http: https:; " +
	"connect-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; " +
	"frame-ancestors 'none'"

// mediaCSP is sent with files from a pack. Packs are untrusted: an .html or
// .svg file opened at /api/rooms/{id}/media would otherwise run its scripts
// in our origin and could read players' tokens from localStorage. The sandbox
// gives such a document an opaque origin, the same as the client's
// <iframe sandbox="allow-scripts">. No frame-ancestors: the client frames
// these files, and the sandbox alone already isolates them.
const mediaCSP = "sandbox allow-scripts"

// noSniff keeps browsers from guessing a type other than Content-Type.
const noSniff = "nosniff"

// withSecurityHeaders adds the headers every response needs.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", noSniff)
		// Room IDs are in the client's URL; external pack media must not
		// receive them.
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func withCSP(policy string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		next.ServeHTTP(w, r)
	})
}
