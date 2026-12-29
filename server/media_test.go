package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// memberLogoURL returns the media URL a room member sees for the pack logo.
func memberLogoURL(t *testing.T, s *Server, room joinResp) string {
	t.Helper()
	s.mu.RLock()
	r := s.rooms[room.RoomID]
	s.mu.RUnlock()
	c := r.ClientByToken(room.Token)
	if c == nil {
		t.Fatal("creator is not a member")
	}
	u := r.View(c).Pack.Logo
	if u == "" {
		t.Fatal("view has no logo URL")
	}
	return u
}

func TestMediaNeedsRoomKey(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, Options{})
	room := createRoom(t, ts.URL)
	if len(room.RoomID) != 32 {
		t.Errorf("room ID %q: want 128 bits (32 hex chars)", room.RoomID)
	}
	logo := memberLogoURL(t, s, room)

	u, err := url.Parse(logo)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	noKey := u.Path + "?p=" + url.QueryEscape(q.Get("p"))
	wrongKey := noKey + "&k=" + strings.Repeat("0", len(q.Get("k")))

	for _, c := range []struct {
		target string
		want   int
	}{
		{logo, http.StatusOK},
		{noKey, http.StatusForbidden},
		{wrongKey, http.StatusForbidden},
	} {
		if code, _ := fetch(t, ts.URL+c.target); code != c.want {
			t.Errorf("GET %s: status %d, want %d", c.target, code, c.want)
		}
	}
}
