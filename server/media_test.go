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
		resp, err := http.Get(ts.URL + c.target)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("GET %s: status %d, want %d", c.target, resp.StatusCode, c.want)
		}
	}
}
