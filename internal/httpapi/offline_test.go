package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

// TestOfflineSeatOverHTTP follows a player the way a browser does: the stream
// breaks, they come back with the same token in time and then too late.
//
//nolint:paralleltest // проверяет таймауты в доли секунды, соседние тесты сбили бы замеры
func TestOfflineSeatOverHTTP(t *testing.T) {
	cfg := entity.DefaultConfig()
	cfg.OfflineTimeout = time.Second
	_, ts := newTestServer(t, &Options{Game: cfg, Timeouts: tinyTimeouts()})
	host := createRoom(t, ts.URL)
	anna := joinRoom(t, ts.URL, host.RoomID, annaName)
	hostLink, hostCookie := streamAccess(t, ts.URL, host)
	openEvents(t.Context(), t, hostLink, hostCookie)
	seat := func() game.SeatView {
		_, view := getStream(t, hostLink, nil, hostCookie)
		return view.Seats[0]
	}

	link, cookie := streamAccess(t, ts.URL, anna)
	ctx, reload := context.WithCancel(t.Context())
	openEvents(ctx, t, link, cookie)
	reload()
	waitFor(t, func() bool { s := seat(); return !s.Online && s.FreesAt > 0 })
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	openEvents(ctx, t, link, cookie)
	time.Sleep(cfg.OfflineTimeout + 200*time.Millisecond)
	if s := seat(); s.Name != annaName || !s.Online {
		t.Fatalf("back in time: %+v", s)
	}

	leave()
	waitFor(t, func() bool { return seat().Empty })
	code, view := getStream(t, link, nil, cookie)
	if code != http.StatusOK || view.Me.Role != entity.RoleViewer || view.Me.Left == nil {
		t.Fatalf("back too late: %d, %+v", code, view.Me)
	}

	// Only the showman frees seats, whoever asks.
	action := ts.URL + "/api/rooms/" + host.RoomID + "/action"
	sit := entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer}
	if code := callAs(t, caller{token: anna.Token}, http.MethodPost, action, sit, nil); code != http.StatusOK {
		t.Fatalf("sit: %d", code)
	}
	free := entity.Action{Type: entity.ActionFreeSeat, Name: annaName, Online: true}
	for _, c := range []struct {
		token string
		want  int
	}{{"", http.StatusForbidden}, {anna.Token, http.StatusConflict}, {host.Token, http.StatusOK}} {
		if code := callAs(t, caller{token: c.token}, http.MethodPost, action, free, nil); code != c.want {
			t.Errorf("free as %q: %d, want %d", c.token, code, c.want)
		}
	}
}
