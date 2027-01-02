package httpapi

import (
	"net/http"
	"net/url"
	"strings"

	"svoyak/internal/usecase/game"
)

// A participant's token never appears in a URL: those end up in logs and
// browser history. Requests carry it in the Authorization header. EventSource
// cannot set headers, so the event stream takes the token from a cookie that
// GET /api/rooms/{id} sets for a member.
//
// The cookie is named after the participant, and the stream's URL says which
// one it wants (participant IDs are public). Two players in one browser thus
// have a cookie each, and a tab reconnects as the player it belongs to.

func bearerToken(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func streamCookieName(clientID string) string { return "svoyak_" + clientID }

// setStreamCookie lets c open the event stream of the room, and nothing else:
// the path limits the cookie to the stream. It lives until the browser is
// closed; opening the room sets it again.
func (s *Server) setStreamCookie(w http.ResponseWriter, r *http.Request, room *game.Room, c *game.Client) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: по локальной сети играют без HTTPS, там Secure не дал бы войти
		Name:     streamCookieName(c.ID),
		Value:    c.Token,
		Path:     "/api/rooms/" + room.ID + "/events",
		Secure:   s.addrs.https(r),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// streamClient is the participant who asks for the event stream, or nil.
func streamClient(r *http.Request, room *game.Room) *game.Client {
	id := r.URL.Query().Get("client")
	cookie, err := r.Cookie(streamCookieName(id))
	if err != nil {
		return nil
	}
	if c := room.ClientByToken(cookie.Value); c != nil && c.ID == id {
		return c
	}
	return nil
}

// fromOtherSite reports a request made by a page of another origin. SameSite
// already keeps the cookie from other sites; this also covers other origins of
// the same site (another port or subdomain) and pack files, whose sandbox
// makes them a foreign origin.
func fromOtherSite(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "": // an old browser, or plain HTTP to a non-local address
	default:
		return true
	}
	origin := r.Header.Get("Origin") // EventSource sends it only across origins
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || u.Host != r.Host
}
