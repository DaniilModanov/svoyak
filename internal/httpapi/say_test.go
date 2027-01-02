package httpapi

import (
	"net/http"
	"testing"

	"svoyak/internal/usecase/game"
)

// TestSecondAnswerRefusal: a client that repeats a request it has heard nothing
// about must be able to tell "the first one has arrived" from a failure.
func TestSecondAnswerRefusal(t *testing.T) {
	t.Parallel()
	_, web := newTestServer(t, &Options{})
	host := createRoom(t, web.URL)
	anna := joinRoom(t, web.URL, host.RoomID, annaName)
	const sent = "Да"
	act := func(member joinResp, a game.Action) (code int, resp errorResp) {
		code = callAs(t, caller{token: member.Token}, http.MethodPost, web.URL+"/api/rooms/"+host.RoomID+"/action", a, &resp)
		return code, resp
	}
	for _, a := range []game.ActionType{game.ActionStart, game.ActionNext, game.ActionPick, game.ActionOpenButtons} {
		if code, resp := act(host, game.Action{Type: a}); code != http.StatusOK {
			t.Fatalf("%s: %d %+v", a, code, resp)
		}
	}
	code, resp := act(anna, game.Action{Type: game.ActionSay, Text: sent})
	if code != http.StatusConflict || resp.Code != "" {
		t.Fatalf("out of turn: %d %+v", code, resp)
	}
	act(anna, game.Action{Type: game.ActionBuzz})
	if code, resp = act(anna, game.Action{Type: game.ActionSay, Text: sent}); code != http.StatusOK {
		t.Fatalf("first: %d %+v", code, resp)
	}
	code, resp = act(anna, game.Action{Type: game.ActionSay, Text: "Нет"})
	if code != http.StatusConflict || resp.Code != "answerSent" || resp.Error == "" {
		t.Fatalf("second: %d %+v", code, resp)
	}
}
