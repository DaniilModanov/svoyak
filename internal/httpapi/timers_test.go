package httpapi

import (
	"net/http"
	"testing"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

// TestCreateRoomWithTimers creates rooms as the form does, with what the
// server itself offers, and checks that it does not take anything else.
func TestCreateRoomWithTimers(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t, &Options{})
	var packs []PackInfo
	call(t, http.MethodGet, ts.URL+"/api/packs", nil, &packs)
	var options entity.TimerOptions
	if code := call(t, http.MethodGet, ts.URL+"/api/timers", nil, &options); code != http.StatusOK {
		t.Fatalf("timers: %d", code)
	}
	tooLong := options.Max
	tooLong.Answer++

	for name, c := range map[string]struct {
		timers *entity.TimerSettings
		code   int
		answer int64 // мс на устный ответ
	}{
		"none":   {nil, http.StatusOK, 20_000},
		"normal": {&entity.TimerSettings{Preset: entity.TimersNormal}, http.StatusOK, 20_000},
		"fast":   {&entity.TimerSettings{Preset: entity.TimersFast}, http.StatusOK, 12_000},
		"custom": {&entity.TimerSettings{Preset: entity.TimersCustom, Custom: &options.Max}, http.StatusOK, 300_000},
		"empty": {
			&entity.TimerSettings{Preset: entity.TimersCustom, Custom: &entity.TimerValues{}}, http.StatusBadRequest, 0,
		},
		"too big": {&entity.TimerSettings{Preset: entity.TimersCustom, Custom: &tooLong}, http.StatusBadRequest, 0},
		"unknown": {&entity.TimerSettings{Preset: "instant"}, http.StatusBadRequest, 0},
	} {
		req := createReq{UserName: showmanName, PackID: packs[0].ID, Role: entity.RoleShowman, Timers: c.timers}
		var host joinResp
		if code := call(t, http.MethodPost, ts.URL+"/api/rooms", req, &host); code != c.code {
			t.Errorf("%s: %d, want %d", name, code, c.code)
		}
		if c.code != http.StatusOK {
			continue
		}
		if got := answerTime(t, ts.URL, host); got != c.answer {
			t.Errorf("%s: %d ms to answer, want %d", name, got, c.answer)
		}
	}
}

// answerTime plays up to the first answer and returns how long it may take.
func answerTime(t *testing.T, base string, host joinResp) int64 {
	t.Helper()
	anna := joinRoom(t, base, host.RoomID, annaName)
	for _, step := range []struct {
		token string
		do    game.ActionType
	}{
		{host.Token, game.ActionStart},
		{host.Token, game.ActionNext},
		{host.Token, game.ActionPick},
		{host.Token, game.ActionOpenButtons},
		{anna.Token, game.ActionBuzz},
	} {
		action := base + "/api/rooms/" + host.RoomID + "/action"
		body := game.Action{Type: step.do}
		if code := callAs(t, caller{token: step.token}, http.MethodPost, action, body, nil); code != http.StatusOK {
			t.Fatalf("%s: %d", step.do, code)
		}
	}
	link, cookie := streamAccess(t, base, host)
	_, view := getStream(t, link, nil, cookie)
	return view.DeadlineDur
}
