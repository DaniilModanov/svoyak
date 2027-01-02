package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// With Options.HostKey set the server is open to strangers: only whoever knows
// the key may upload packs, create rooms and see the lists of both. Players
// need just the invitation: the room ID in it cannot be guessed.
//
// The key travels in a header, never in a URL, and is not logged.

const (
	hostKeyHeader = "X-Host-Key"
	minHostKeyLen = 12
	maxHostKeyLen = 128
)

var errHostKey = errors.New("ключ хозяина")

// checkHostKey refuses keys that are easy to guess or do not fit in a header.
func checkHostKey(key string) error {
	if len(key) < minHostKeyLen || len(key) > maxHostKeyLen {
		return fmt.Errorf("%w: нужно от %d до %d символов", errHostKey, minHostKeyLen, maxHostKeyLen)
	}
	for _, c := range key {
		if c <= ' ' || c > '~' {
			return fmt.Errorf("%w: только латинские буквы, цифры и знаки, без пробелов", errHostKey)
		}
	}
	return nil
}

type hostResp struct {
	KeyRequired bool `json:"keyRequired"`
	// Instance is Options.Instance: it lets a script make sure that this very
	// server answers.
	Instance string `json:"instance,omitempty"`
}

func (s *Server) handleHost(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, hostResp{KeyRequired: s.opt.HostKey != "", Instance: s.opt.Instance})
}

// handleHostCheck lets the page check the key before it sends a big file.
func (*Server) handleHostCheck(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// hostOnly lets in requests with the host key, if the server has one. The body
// of a refused request is not read.
func (s *Server) hostOnly(next http.HandlerFunc) http.HandlerFunc {
	if s.opt.HostKey == "" {
		return next
	}
	want := sha256.Sum256([]byte(s.opt.HostKey))
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get(hostKeyHeader)
		if key == "" { // not a guess
			w.Header().Set("Connection", "close")
			writeErr(w, http.StatusUnauthorized, "Нужен ключ хозяина: он показан в окне, где запущен сервер")
			return
		}
		addr := s.addrs.of(r)
		// Spent before the check and given back if the key is right, as with
		// the passwords of rooms.
		if wait := s.hostKeys.take(addr, time.Now()); wait > 0 {
			w.Header().Set("Connection", "close")
			writeTooMany(w, wait, "Слишком много неверных ключей")
			return
		}
		got := sha256.Sum256([]byte(key)) // equal lengths, or the comparison would give away the length
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("Connection", "close")
			writeErr(w, http.StatusUnauthorized, "Неверный ключ хозяина")
			return
		}
		s.hostKeys.refund(addr)
		next(w, r)
	}
}

// limited refuses requests of an address over the limit of l.
func (s *Server) limited(l *limiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if wait := l.take(s.addrs.of(r), time.Now()); wait > 0 {
			w.Header().Set("Connection", "close")
			writeTooMany(w, wait, "Слишком много запросов")
			return
		}
		next(w, r)
	}
}
