package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

// streamAccess opens the room as its member, like the client does, and returns
// what the browser then uses for the event stream.
func streamAccess(t *testing.T, base string, member joinResp) (link string, cookie *http.Cookie) {
	t.Helper()
	var info roomResp
	room := base + "/api/rooms/" + member.RoomID
	code, header := request(t, caller{token: member.Token}, http.MethodGet, room, nil, &info)
	if code != http.StatusOK || info.ClientID == "" {
		t.Fatalf("room as a member: %d %+v", code, info)
	}
	cookies := (&http.Response{Header: header}).Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies: %v", cookies)
	}
	return room + "/events?client=" + info.ClientID, cookies[0]
}

// getStream asks for the event stream and returns the status and, on success,
// the first view.
func getStream(t *testing.T, link string, header http.Header, cookies ...*http.Cookie) (int, game.View) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, header)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp)
	var view game.View
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, view
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &view); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, view
}

func joinRoom(t *testing.T, base, roomID, name string) joinResp {
	t.Helper()
	var res joinResp
	req := joinReq{UserName: name, Role: entity.RolePlayer}
	if code := call(t, http.MethodPost, base+"/api/rooms/"+roomID+"/join", req, &res); code != http.StatusOK {
		t.Fatalf("join: %d", code)
	}
	return res
}

// TestTokenInURLRefused: the server does not take a token from a URL any more,
// so no client can go on leaking it into logs.
func TestTokenInURLRefused(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{})
	room := createRoom(t, ts.URL)
	base := ts.URL + "/api/rooms/" + room.RoomID
	query := "?token=" + room.Token
	if code := call(t, http.MethodGet, base+"/events"+query, nil, nil); code != http.StatusForbidden {
		t.Errorf("events: %d", code)
	}
	chat := entity.Action{Type: entity.ActionChat, Text: "привет"}
	if code := call(t, http.MethodPost, base+"/action"+query, chat, nil); code != http.StatusForbidden {
		t.Errorf("action: %d", code)
	}
	var info roomResp
	call(t, http.MethodGet, base+query, nil, &info)
	if info.ClientID != "" {
		t.Error("room recognised a member by the URL")
	}

	who := caller{token: room.Token}
	if code := callAs(t, who, http.MethodPost, base+"/action", chat, nil); code != http.StatusOK {
		t.Errorf("action with the header: %d", code)
	}
	link, cookie := streamAccess(t, ts.URL, room)
	code, view := getStream(t, link, nil, cookie)
	if code != http.StatusOK {
		t.Fatalf("events with the cookie: %d", code)
	}
	if strings.Contains(link+view.Pack.Logo, room.Token) {
		t.Error("the token is in a URL given to the client")
	}
}

// TestTwoPlayersInOneBrowser: the browser holds both players' cookies, and each
// tab, reconnecting included, gets its own player.
func TestTwoPlayersInOneBrowser(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{})
	room := createRoom(t, ts.URL)
	annaLink, annaCookie := streamAccess(t, ts.URL, joinRoom(t, ts.URL, room.RoomID, annaName))
	borisLink, borisCookie := streamAccess(t, ts.URL, joinRoom(t, ts.URL, room.RoomID, "Борис"))

	for range 2 { // the second time is a reconnect: same URL, same cookies
		for link, name := range map[string]string{annaLink: annaName, borisLink: "Борис"} {
			code, view := getStream(t, link, nil, annaCookie, borisCookie)
			if code != http.StatusOK || view.Me.Name != name {
				t.Errorf("%s: status %d, connected as %q", name, code, view.Me.Name)
			}
		}
	}
	if code, _ := getStream(t, annaLink, nil, borisCookie); code != http.StatusForbidden {
		t.Errorf("Anna's stream with Boris's cookie: %d", code)
	}
	forged := http.Header{"Cookie": {annaCookie.Name + "=" + borisCookie.Value}}
	if code, _ := getStream(t, annaLink, forged); code != http.StatusForbidden {
		t.Errorf("Anna's stream with Boris's token: %d", code)
	}
}

func TestStreamCookieAttributes(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t, &Options{ClientIPHeader: testIPHeader})
	room := createRoom(t, ts.URL)
	target := "/api/rooms/" + room.RoomID
	for _, c := range []struct {
		name, peer, proto string
		secure            bool
	}{
		{"plain HTTP", "192.168.1.7:1", "", false},
		{"HTTPS tunnel", "127.0.0.1:1", "https", true},
		{"HTTPS claimed by the client", "192.168.1.7:1", "https", false},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
		r.RemoteAddr = c.peer
		r.Header.Set("Authorization", "Bearer "+room.Token)
		r.Header.Set("X-Forwarded-Proto", c.proto)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("%s: cookies %v", c.name, cookies)
		}
		got := cookies[0]
		if got.Path != target+"/events" || !got.HttpOnly ||
			got.SameSite != http.SameSiteStrictMode || got.Secure != c.secure {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// A stranger gets no cookie.
	_, header := request(t, caller{token: "0123"}, http.MethodGet, ts.URL+target, nil, nil)
	if header.Get("Set-Cookie") != "" {
		t.Error("cookie for a wrong token")
	}
}

// TestStreamCrossSite: even if a browser attached the cookie, another origin
// cannot open the stream.
func TestStreamCrossSite(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{})
	link, cookie := streamAccess(t, ts.URL, createRoom(t, ts.URL))
	const site, origin = "Sec-Fetch-Site", "Origin"
	for _, c := range []struct {
		name, value string
		want        int
	}{
		{site, "same-origin", http.StatusOK},
		{site, "cross-site", http.StatusForbidden},
		{site, "same-site", http.StatusForbidden},
		{origin, ts.URL, http.StatusOK},
		{origin, "https://evil.example", http.StatusForbidden},
		{origin, "null", http.StatusForbidden}, // a pack's HTML in its sandbox
	} {
		if code, _ := getStream(t, link, http.Header{c.name: {c.value}}, cookie); code != c.want {
			t.Errorf("%s: %s: %d, want %d", c.name, c.value, code, c.want)
		}
	}
}
