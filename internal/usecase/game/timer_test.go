package game

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
)

// checkClock: the timer goes if and only if the game does.
func checkClock(t *testing.T, when string) func(r *Room) {
	t.Helper()
	return func(r *Room) {
		t.Helper()
		if r.paused && r.inPhase(PhaseLobby, PhaseGameOver) {
			t.Fatalf("%s: paused with no game on", when)
		}
		if r.timer != nil && r.timer.until.IsZero() != r.paused {
			t.Fatalf("%s: %s, paused = %v, timer = %+v", when, r.phase, r.paused, r.timer)
		}
	}
}

func (g *game) pause()  { g.t.Helper(); g.ok(g.host, Action{Type: ActionPause}) }
func (g *game) resume() { g.t.Helper(); g.ok(g.host, Action{Type: ActionResume}) }

// addTime extends the timer the showman sees now.
func (g *game) addTime() {
	g.t.Helper()
	g.ok(g.host, Action{Type: ActionAddTime, Timer: g.r.View(g.host).TimerID})
}

// left is how much time the clients show.
func (g *game) left() time.Duration {
	v := g.r.View(g.host)
	if v.Paused {
		return time.Duration(v.TimeLeft) * time.Millisecond
	}
	return time.Until(time.UnixMilli(v.Deadline))
}

func (g *game) wantLeft(want time.Duration) {
	g.t.Helper()
	if got := g.left(); got != want {
		g.t.Fatalf("time left = %v, want %v", got, want)
	}
}

// ---- settings ----

func TestTimerSettings(t *testing.T) {
	t.Parallel()
	def := DefaultConfig()
	for name, s := range map[string]*TimerSettings{"none": nil, "normal": {Preset: TimersNormal}} {
		if got, err := def.WithTimers(s); err != nil || got != def {
			t.Errorf("%s: %+v, %v; want today's timings", name, got, err)
		}
	}

	options := def.TimerOptions()
	for _, p := range options.Presets {
		byName, err := def.WithTimers(&TimerSettings{Preset: p.Preset, ManualAnswer: true})
		if err != nil || !byName.ManualAnswer {
			t.Fatalf("%s: %+v, %v", p.Preset, byName, err)
		}
		byValue, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &p.Values, ManualAnswer: true})
		if err != nil || byName != byValue {
			t.Errorf("%s is shown as %+v, but plays as %+v (%v)", p.Preset, p.Values, byName, err)
		}
	}

	want := def
	want.ButtonTime, want.AnswerTime, want.AnswerShowTime = 2*time.Second, 5*time.Second, 2*time.Second
	want.WrittenTime, want.FinalStakeTime, want.FinalTime = 10*time.Second, 10*time.Second, 10*time.Second
	if got, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &options.Min}); err != nil || got != want {
		t.Errorf("lowest: %+v, %v", got, err)
	}
	if _, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &options.Max}); err != nil {
		t.Errorf("highest: %v", err)
	}
}

func TestTimerSettingsRefused(t *testing.T) {
	t.Parallel()
	def := DefaultConfig()
	options := def.TimerOptions()
	for _, f := range timerFields() {
		for _, seconds := range []int{f.low - 1, f.high + 1, 0, -1, 1 << 62} {
			v := options.Presets[1].Values
			*f.value(&v) = seconds
			_, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &v})
			if !errors.Is(err, errTimerRange) {
				t.Errorf("%s = %d: %v", f.label, seconds, err)
			}
		}
	}
	if _, err := def.WithTimers(&TimerSettings{Preset: TimersCustom}); !errors.Is(err, errTimerCustom) {
		t.Errorf("no values: %v", err)
	}
	if _, err := def.WithTimers(&TimerSettings{Preset: "instant"}); !errors.Is(err, errTimerPreset) {
		t.Errorf("unknown preset: %v", err)
	}
}

// ---- pause ----

// timedPhases brings a new game to each phase that ends by itself. Every timer
// is an hour, except for reading.
func timedPhases() map[string]func(t *testing.T) *game {
	final := func(t *testing.T) *game {
		t.Helper()
		g, _ := onlineGame(t, 2, plain(1), 1)
		g.setScores(500, 300)
		g.ok(g.host, Action{Type: ActionNextRound})
		return g
	}
	ask := func(kind string, then ...Action) func(t *testing.T) *game {
		return func(t *testing.T) *game {
			t.Helper()
			g, _ := onlineGame(t, 2, []entity.Question{question(100, kind), question(200, "")}, 0)
			g.pick(0)
			for _, a := range then {
				who := g.host
				if a.Type == ActionBuzz {
					who = g.players[0]
				}
				g.ok(who, a)
			}
			return g
		}
	}
	open := Action{Type: ActionOpenButtons}
	return map[string]func(t *testing.T) *game{
		"round intro": final,
		"final stakes": func(t *testing.T) *game {
			t.Helper()
			g := final(t)
			g.ok(g.host, Action{Type: ActionNext})
			g.wantPhase(PhaseFinalStake)
			return g
		},
		"final question": func(t *testing.T) *game {
			t.Helper()
			g := final(t)
			g.ok(g.host, Action{Type: ActionNext})
			g.ok(g.host, Action{Type: ActionNext})
			g.wantPhase(PhaseWritten)
			return g
		},
		reading:            ask(""),
		"buttons":          ask("", open),
		answering:          ask("", open, Action{Type: ActionBuzz}),
		"own question":     ask(entity.QForYourself, open),
		"right answer":     ask("", Action{Type: ActionSkip}),
		"question for all": ask(entity.QForAll),
	}
}

// TestPauseHoldsEveryTimer: whatever the game was about to do by itself, it
// does exactly as much later as the pause lasted.
func TestPauseHoldsEveryTimer(t *testing.T) {
	t.Parallel()
	for name, start := range timedPhases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := start(t)
				id := g.r.View(g.host).TimerID
				full := g.left()
				wait(time.Second)
				g.pause()
				g.pause() // again, from another tab
				wait(24 * time.Hour)
				v := g.r.View(g.players[0])
				if !v.Paused || v.Deadline != 0 || v.DeadlineDur != full.Milliseconds() || v.TimerID != id {
					t.Fatalf("view on pause: %+v", v)
				}
				g.wantLeft(full - time.Second)

				g.resume()
				wait(time.Second)
				g.resume() // must not start the time anew
				g.wantLeft(full - 2*time.Second)
				wait(full - 2*time.Second - time.Millisecond)
				if v := g.r.View(g.host); v.Paused || v.TimerID != id {
					t.Fatalf("the timer ended early: %+v", v)
				}
				wait(time.Millisecond)
				if g.r.View(g.host).TimerID == id && g.phase() != PhaseWrittenJudge && g.phase() != PhaseChoose {
					t.Fatalf("nothing happened when the time was up: %s", g.phase())
				}
			})
		})
	}
}

// TestPauseStopsMoves: during a pause nobody moves the game on, not even the
// showman, but they may still settle the dispute.
func TestPauseStopsMoves(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	p := g.players
	g.pause()
	g.fails(p[0], Action{Type: ActionPick}, "на паузе")
	g.fails(g.host, Action{Type: ActionPick}, "на паузе")
	g.fails(g.host, Action{Type: ActionNextRound}, "на паузе")
	g.resume()
	g.pick(0)
	g.ok(g.host, Action{Type: ActionOpenButtons})
	g.pause()
	g.fails(p[0], Action{Type: ActionBuzz}, "на паузе")
	g.resume()
	g.ok(p[0], Action{Type: ActionBuzz})
	g.pause()
	g.fails(p[0], Action{Type: ActionSay, Text: rightAnswer}, "на паузе")
	g.fails(g.host, Action{Type: ActionJudge, Correct: true}, "на паузе")
	g.fails(g.host, Action{Type: ActionSkip}, "на паузе")
	g.ok(p[1], Action{Type: ActionChat, Text: "спорно"})
	g.ok(g.host, Action{Type: ActionSetScore, Seat: 1, Amount: 50})

	// Freeing the seat of the one who answers opens the buttons, but the time
	// to press them starts with the game.
	g.free(0)
	g.wantPhase(PhaseQuestion)
	g.with(checkClock(t, "after freeing a seat"))
	g.wantLeft(time.Hour)
	g.fails(p[1], Action{Type: ActionBuzz}, "на паузе")
	g.resume()
	g.ok(p[1], Action{Type: ActionBuzz})
	g.wantScores(0, 50)
}

func TestPauseOnlyDuringGame(t *testing.T) {
	t.Parallel()
	g := newGame(t, 1, plain(1), 1)
	g.setScores(100)
	g.ok(g.host, Action{Type: ActionNextRound})
	g.ok(g.host, Action{Type: ActionNext})
	g.pause()
	g.free(0) // the last finalist: the game ends, and the pause with it
	g.wantPhase(PhaseGameOver)
	g.with(checkClock(t, "after the game"))
	g.fails(g.host, Action{Type: ActionPause}, "недоступно")
	g.ok(g.host, Action{Type: ActionRestart})
	g.fails(g.host, Action{Type: ActionPause}, "недоступно")
	g.resume() // nothing to resume, and nothing breaks
}

func TestFalseStartWaitsOutPause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 1, plain(1), 0)
		g.pick(0)
		g.fails(g.players[0], Action{Type: ActionBuzz}, "Фальстарт")
		g.pause()
		wait(time.Minute)
		g.resume()
		g.ok(g.host, Action{Type: ActionOpenButtons})
		g.ok(g.players[0], Action{Type: ActionBuzz})
		if a := g.answerer(); a != -1 {
			t.Fatal("the pause cancelled the penalty for a false start")
		}
		wait(time.Second)
		g.ok(g.players[0], Action{Type: ActionBuzz})
		if a := g.answerer(); a != 0 {
			t.Fatalf("answerer = %d, want 0", a)
		}
	})
}

// ---- pause and absent participants ----

func TestPauseKeepsSeats(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 3, plain(1), 0)
		p := g.players
		off[p[0]]()
		wait(awayTime - time.Minute)
		g.pause()
		off[p[1]]() // left during the pause
		wait(10 * awayTime)
		for i := range 2 {
			g.wantSeat(p[i], i)
			if s := g.r.View(g.host).Seats[i]; s.Online || s.FreesAt != 0 {
				t.Fatalf("seat on pause: %+v", s)
			}
		}

		// The countdowns go on from where they stopped.
		g.resume()
		if s := g.r.View(g.host).Seats[0]; s.FreesAt != time.Now().Add(time.Minute).UnixMilli() {
			t.Fatalf("seat after the pause: %+v", s)
		}
		wait(time.Minute)
		g.wantSeat(p[0], -1)
		g.wantSeat(p[1], 1)
		wait(awayTime - time.Minute)
		g.wantSeat(p[1], -1)
		g.wantSeat(p[2], 2)
	})
}

// The showman pauses the game and never returns.
func TestNewShowmanResumes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(1), 0)
		p := g.players
		g.pick(0)
		g.ok(g.host, Action{Type: ActionOpenButtons})
		g.ok(p[0], Action{Type: ActionBuzz})
		g.pause()
		off[g.host]()
		wait(awayTime)
		if v := g.r.View(p[1]); v.Showman != nil || !v.Paused {
			t.Fatalf("showman = %+v, paused = %v", v.Showman, v.Paused)
		}
		g.fails(p[1], Action{Type: ActionResume}, "только ведущий")
		g.ok(p[1], Action{Type: ActionSeat, Role: RoleShowman})
		g.ok(p[1], Action{Type: ActionResume})
		g.ok(p[1], Action{Type: ActionJudge, Correct: true})
		g.wantScores(100)
	})
}

// ---- +10 seconds ----

func TestAddTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 1, plain(2), 0)
		g.with(func(r *Room) { r.cfg.ButtonTime = 5 * time.Second })
		g.fails(g.host, Action{Type: ActionAddTime}, "уже закончился") // choosing has no timer
		g.pick(0)
		g.ok(g.host, Action{Type: ActionOpenButtons})
		wait(2 * time.Second)
		g.addTime()
		g.wantLeft(13 * time.Second)
		if v := g.r.View(g.host); v.DeadlineDur != 13_000 {
			t.Fatalf("the bar is over 100 %%: %d", v.DeadlineDur)
		}
		g.pause()
		g.addTime()
		g.wantLeft(23 * time.Second)
		wait(time.Hour)
		g.resume()
		wait(23*time.Second - time.Millisecond)
		g.wantPhase(PhaseQuestion)
		stale := g.r.View(g.host).TimerID
		wait(time.Millisecond)
		g.wantPhase(PhaseAnswer)

		// Pressed a moment too late: the next timer is not the one that was meant.
		g.fails(g.host, Action{Type: ActionAddTime, Timer: stale}, "уже закончился")
		g.wantLeft(time.Hour)
	})
}

func TestAddTimeCap(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 1, plain(1), 0)
		g.pick(0)
		g.ok(g.host, Action{Type: ActionOpenButtons})
		for range maxAddTime / addTimeStep {
			g.addTime()
		}
		v := g.r.View(g.host)
		if v.CanAddTime {
			t.Fatal("the client offers to add even more")
		}
		g.fails(g.host, Action{Type: ActionAddTime, Timer: v.TimerID}, "не добавить")
		g.pause() // a pause does not lift the cap
		g.resume()
		g.fails(g.host, Action{Type: ActionAddTime, Timer: v.TimerID}, "не добавить")
		g.wantLeft(time.Hour + maxAddTime)
		g.ok(g.players[0], Action{Type: ActionBuzz})
		g.addTime() // the next timer may be extended again
	})
}

func TestOnlyShowmanControlsTime(t *testing.T) {
	t.Parallel()
	g := newGame(t, 1, plain(1), 0)
	viewer := join(t, g.r, "Зритель", RoleViewer)
	g.with(func(r *Room) { r.hostID = g.players[0].ID }) // the creator has no say either
	g.pick(0)
	timer := g.r.View(g.host).TimerID
	for _, paused := range []bool{false, true} {
		for _, c := range []*Client{g.players[0], viewer} {
			for _, a := range []ActionType{ActionPause, ActionResume, ActionAddTime} {
				g.fails(c, Action{Type: a, Timer: timer}, "только ведущий")
			}
		}
		if v := g.r.View(g.host); v.Paused != paused {
			t.Fatalf("paused = %v, want %v", v.Paused, paused)
		}
		g.pause()
	}
}

// ---- the showman decides when the answer is over ----

// manualGame has a player answering with the time already up.
func manualGame(t *testing.T) (g *game, off map[*Client]func()) {
	t.Helper()
	g, off = onlineGame(t, 2, plain(2), 0)
	g.with(func(r *Room) {
		r.cfg.ManualAnswer = true
		r.cfg.AnswerTime = 20 * time.Second
	})
	g.pick(0)
	g.ok(g.host, Action{Type: ActionOpenButtons})
	g.ok(g.players[0], Action{Type: ActionBuzz})
	if v := g.r.View(g.host); !v.TimerManual || v.Deadline == 0 || v.DeadlineDur != 20_000 {
		t.Fatalf("the timer is not shown: %+v", v)
	}
	wait(time.Hour)
	g.wantPhase(PhaseQuestion)
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}
	g.wantScores(0, 0)
	return g, off
}

// manualEndings are the ways out of an answer whose time is up.
func manualEndings() map[string]func(g *game, off map[*Client]func()) {
	return map[string]func(g *game, off map[*Client]func()){
		"judged right": func(g *game, _ map[*Client]func()) {
			g.ok(g.host, Action{Type: ActionJudge, Correct: true})
			g.wantScores(100, 0)
			g.wantPhase(PhaseAnswer)
		},
		"judged wrong, the rest is timed": func(g *game, _ map[*Client]func()) {
			g.ok(g.host, Action{Type: ActionJudge})
			g.wantScores(-100, 0)
			g.wantPhase(PhaseQuestion)
			wait(time.Hour)
			g.wantPhase(PhaseAnswer)
		},
		"skipped": func(g *game, _ map[*Client]func()) {
			g.ok(g.host, Action{Type: ActionSkip})
			g.wantPhase(PhaseAnswer)
			g.wantScores(0, 0)
		},
		"paused and extended after the end": func(g *game, _ map[*Client]func()) {
			g.pause()
			g.wantLeft(0)
			g.resume()
			g.addTime()
			g.wantLeft(10 * time.Second)
			wait(time.Hour)
			g.wantPhase(PhaseQuestion)
		},
		"judged after the player has gone": func(g *game, off map[*Client]func()) {
			off[g.players[0]]()
			wait(time.Minute)
			g.ok(g.host, Action{Type: ActionJudge, Correct: true})
			g.wantScores(100, 0)
		},
		"the player's seat times out": func(g *game, off map[*Client]func()) {
			off[g.players[0]]()
			wait(awayTime)
			g.wantPhase(PhaseQuestion)
			g.ok(g.players[1], Action{Type: ActionBuzz})
			g.ok(g.host, Action{Type: ActionJudge, Correct: true})
			g.wantPhase(PhaseAnswer)
		},
		"the player's seat is freed": func(g *game, _ map[*Client]func()) {
			g.free(0)
			g.ok(g.host, Action{Type: ActionSkip})
			g.wantPhase(PhaseAnswer)
		},
		"the showman is replaced": func(g *game, off map[*Client]func()) {
			off[g.host]()
			wait(awayTime)
			g.wantPhase(PhaseQuestion)
			g.ok(g.players[1], Action{Type: ActionSeat, Role: RoleShowman})
			g.ok(g.players[1], Action{Type: ActionJudge, Correct: true})
			g.wantScores(100)
		},
	}
}

func TestManualAnswer(t *testing.T) {
	t.Parallel()
	for name, play := range manualEndings() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g, off := manualGame(t)
				play(g, off)
			})
		})
	}
}

// ---- races ----

// TestHeldTimerDoesNothing: the timer has fired, but the showman gets the lock
// first. The game must stay where it was, and go on when it is let to.
func TestHeldTimerDoesNothing(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(r *Room) error{
		"pause": func(r *Room) error { return r.onPause(Action{}) },
		"pause and resume": func(r *Room) error {
			return errors.Join(r.onPause(Action{}), r.onAddTime(Action{Timer: r.timer.id}), r.onResume(Action{}))
		},
		"+10": func(r *Room) error { return r.onAddTime(Action{Timer: r.timer.id}) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGame(t, 1, plain(1), 0)
			g.pick(0)
			g.with(func(r *Room) {
				r.cfg.ButtonTime = time.Millisecond
				r.readingDone()
				time.Sleep(20 * time.Millisecond) // the timer goroutine waits for the lock
				if err := act(r); err != nil {
					t.Error(err)
				}
			})
			time.Sleep(20 * time.Millisecond)
			g.wantPhase(PhaseQuestion)
			if name == "pause" {
				g.resume() // the time was up: the question ends now, and once
				for g.phase() != PhaseAnswer {
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
}

// TestConcurrentPause has everyone pressing everything while the timers run
// out, for the race detector. Whatever wins, the game still plays afterwards.
func TestConcurrentPause(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, plain(40), 0)
	g.with(func(r *Room) {
		tick := 50 * time.Microsecond
		r.cfg.ButtonTime, r.cfg.AnswerTime, r.cfg.AnswerShowTime = tick, tick, tick
		r.cfg.OfflineTimeout = tick
	})
	_, off := g.r.Subscribe(g.host)
	defer off()
	var wg sync.WaitGroup
	spam := func(c *Client, next func(i int) Action) {
		wg.Go(func() {
			for i := range 300 {
				g.try(c, next(i))
				g.with(checkClock(t, "in the middle"))
			}
		})
	}
	for range 2 { // two tabs of the showman
		spam(g.host, func(int) Action { return Action{Type: ActionPause} })
		spam(g.host, func(int) Action { return Action{Type: ActionResume} })
		spam(g.host, func(int) Action { return Action{Type: ActionAddTime, Timer: g.r.View(g.host).TimerID} })
	}
	spam(g.host, func(i int) Action { return Action{Type: ActionPick, Question: i % 40} })
	spam(g.host, func(int) Action { return Action{Type: ActionOpenButtons} })
	spam(g.host, func(i int) Action { return Action{Type: ActionJudge, Correct: i%2 == 0} })
	for i, c := range g.players {
		spam(c, func(int) Action { return Action{Type: ActionBuzz} })
		spam(c, func(int) Action { return Action{Type: ActionSay, Text: rightAnswer} })
		wg.Go(func() { g.comeAndGo(c, i) })
	}
	wg.Wait()
	g.with(checkNotStuck(t, "at the end"))
	g.resume()
	if g.r.View(g.host).Paused {
		t.Fatal("still paused")
	}
}

// A request may still hold a room that has been closed. Nothing it does starts
// a timer again.
func TestClosedRoomStartsNoTimers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(2), 0)
		g.pick(0)
		g.r.Close()
		off[g.players[0]]()
		g.ok(g.host, Action{Type: ActionOpenButtons})
		wait(24 * time.Hour)
		g.wantPhase(PhaseQuestion)
		g.wantSeat(g.players[0], 0)
	})
}
