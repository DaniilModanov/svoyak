package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"svoyak/game"
)

// maxLoss is how much of the game a crash may cost, as the README promises.
const maxLoss = 2 * time.Second

func (p *process) act(t *testing.T, room, token, action string) {
	t.Helper()
	var ok struct{ OK bool }
	p.do(t, p.request(t, http.MethodPost, room+"/action", token, strings.NewReader(action)), &ok)
}

// state is what a member sees, without what a restart may change: the clock,
// the feed and who is online.
func (p *process) state(t *testing.T, room, token string) game.View {
	t.Helper()
	data, _ := p.watch(t, room, token)
	var v game.View
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		t.Fatal(err)
	}
	v.ServerNow, v.Deadline, v.Room.Online, v.Feed = 0, 0, 0, nil
	v.Showman.Online, v.Showman.FreesAt = false, 0
	for i := range v.Seats {
		v.Seats[i].Online, v.Seats[i].FreesAt = false, 0
	}
	return v
}

// TestGameSurvivesKill plays with the real program: it is killed in the middle
// of an answer, started again and later stopped in the ordinary way. Each time
// the players come back with the tokens they had.
func TestGameSurvivesKill(t *testing.T) {
	t.Parallel()
	bin := buildServer(t)
	p := start(t, bin)
	room, host := p.room(t)
	var anna struct{ Token string }
	p.do(t, p.request(t, http.MethodPost, room+"/join", "",
		strings.NewReader(`{"userName":"Анна","role":"player"}`)), &anna)
	p.events(t, room, host)
	p.events(t, room, anna.Token)
	for _, a := range []string{"start", "next", "pick", "openButtons"} {
		p.act(t, room, host, `{"type":"`+a+`"}`)
	}
	p.act(t, room, host, `{"type":"setScore","amount":300}`)
	p.act(t, room, anna.Token, `{"type":"buzz"}`)
	p.act(t, room, anna.Token, `{"type":"say","text":"Кот"}`)
	want := map[string]game.View{host: p.state(t, room, host), anna.Token: p.state(t, room, anna.Token)}
	if v := want[anna.Token]; v.Phase != game.PhaseQuestion || v.Question.Spoken != "Кот" || v.Seats[0].Score != 300 {
		t.Fatalf("before: %+v", v)
	}
	time.Sleep(maxLoss)

	for _, sig := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
		p.signal(t, sig)
		if code := p.exitCode(t); (code == 0) != (sig == syscall.SIGTERM) {
			t.Fatalf("%v: exit code %d", sig, code)
		}
		p = startIn(t, bin, p.uploads, p.saves)
		for token, before := range want {
			got := p.state(t, room, token)
			if !got.Paused || got.TimeLeft <= 0 {
				t.Errorf("%v: paused = %v, %d ms left", sig, got.Paused, got.TimeLeft)
			}
			got.Paused, got.TimeLeft = false, 0
			if !reflect.DeepEqual(got, before) {
				t.Errorf("%v: after restart\n%+v\nbefore\n%+v", sig, got, before)
			}
		}
	}

	p.act(t, room, host, `{"type":"resume"}`)
	p.act(t, room, host, `{"type":"judge","correct":true}`)
	if v := p.state(t, room, anna.Token); v.Phase != game.PhaseAnswer || v.Seats[0].Score != 400 {
		t.Errorf("the game does not go on: %+v", v)
	}
	if files, err := filepath.Glob(filepath.Join(p.saves, "*")); err != nil || len(files) != 1 {
		t.Errorf("saves: %v, %v", files, err)
	}
}
