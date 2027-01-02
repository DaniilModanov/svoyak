package game

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
)

const (
	pictureURL = "https://example.com/a.png"
	secondPick = 1
)

// withMedia puts a picture after the text of the question and in its answer.
func withMedia(q entity.Question) entity.Question {
	q.Params = append(slices.Clone(q.Params), entity.Param{Name: "answer", Items: []entity.Item{
		{Value: "Вот он"}, {Type: entity.ItemImage, Value: pictureURL},
	}})
	q.Params[0].Items = append(slices.Clone(q.Params[0].Items), entity.Item{Type: entity.ItemImage, Value: pictureURL})
	return q
}

// loadingGame is an online game of three with a question of this kind about to
// be picked. Seat 0 chooses.
func loadingGame(t *testing.T, kind string) (g *game, off map[*Client]func()) {
	t.Helper()
	g, off = onlineGame(t, 3, []entity.Question{withMedia(question(100, kind)), withMedia(question(200, kind))}, 0)
	g.setScores(500, 300, 100)
	g.with(func(r *Room) { // short ones, so that a clock started too early shows
		r.cfg.ButtonTime, r.cfg.WrittenTime = 5*time.Second, 30*time.Second
		r.cfg.AnswerShowTime, r.cfg.FinalTime = 5*time.Second, 45*time.Second
	})
	return g, off
}

func (g *game) waitID() int { return g.r.View(g.host).TimerID }

func (g *game) ready(who ...*Client) {
	g.t.Helper()
	id := g.waitID()
	for _, c := range who {
		g.ok(c, entity.Action{Type: entity.ActionReady, Timer: id})
	}
}

func (g *game) wantLoading(want ...string) {
	g.t.Helper()
	v := g.r.View(g.host)
	if v.Loading == nil {
		g.t.Fatalf("the clock goes, want it to wait for %v", want)
	}
	if v.Deadline != 0 || v.DeadlineDur != 0 || v.TimeLeft != 0 || v.CanAddTime {
		g.t.Errorf("a clock is shown during the wait: %+v", v)
	}
	if !slices.Equal(v.Loading.Waiting, want) {
		g.t.Fatalf("waiting for %v, want %v", v.Loading.Waiting, want)
	}
}

// wantStarted: the clock has just started and has all of its time.
func (g *game) wantStarted(full time.Duration) {
	g.t.Helper()
	v := g.r.View(g.host)
	if v.Loading != nil {
		g.t.Fatalf("still waiting for %v", v.Loading.Waiting)
	}
	g.wantLeft(full)
}

const pictureReading = 4*time.Second + 7*65*time.Millisecond // «Вопрос?» and a picture

func TestClockWaitsForEverybody(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		p := g.players
		g.pick(0)
		g.wantLoading("Ведущий", "Игрок1", "Игрок2", "Игрок3")
		g.ready(p[0])

		// The first to load it gains nothing: no answer, no text, and no penalty.
		for _, c := range p {
			g.ok(c, entity.Action{Type: entity.ActionBuzz})
		}
		view := g.r.View(p[0])
		if view.Loading.Needed || view.Question.ButtonsOpen || view.Question.Answerer != -1 {
			t.Errorf("after ready and buzz: %+v %+v", view.Loading, view.Question)
		}
		if c := view.Question.Content; len(c) != 1 || c[0].URL != pictureURL {
			t.Errorf("sent during the wait: %+v, want only what has to be loaded", c)
		}
		g.fails(g.host, entity.Action{Type: entity.ActionOpenButtons}, "ещё загружается")
		g.fails(g.host, entity.Action{Type: entity.ActionNext}, "ещё загружается")

		wait(10 * time.Second)
		g.ready(p[1], g.host)
		g.wantLoading("Игрок3")
		g.ready(p[2])
		g.wantStarted(pictureReading)
		if c := g.r.View(p[0]).Question.Content; len(c) != 2 {
			t.Errorf("sent after the wait: %+v", c)
		}
		g.fails(p[0], entity.Action{Type: entity.ActionBuzz}, "Фальстарт")
		wait(pictureReading)
		g.wantLeft(5 * time.Second)
		g.ok(p[1], entity.Action{Type: entity.ActionBuzz})
		if a := g.answerer(); a != 1 {
			t.Errorf("answerer = %d", a)
		}
	})
}

func TestSlowPlayerCosts15Seconds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		g.pick(0)
		late := g.waitID()
		g.ready(g.host, g.players[0], g.players[2])
		g.fails(g.host, entity.Action{Type: entity.ActionAddTime, Timer: late}, "Больше времени")
		wait(maxLoading - time.Millisecond)
		g.wantLoading("Игрок2")
		wait(time.Millisecond)
		g.wantStarted(pictureReading)
		feed := g.r.View(g.host).Feed
		if last := feed[len(feed)-1].Text; !strings.HasSuffix(last, "не у всех: Игрок2") {
			t.Errorf("feed: %q", last)
		}
		g.fails(g.players[1], entity.Action{Type: entity.ActionReady, Timer: late}, "уже начался")
		wait(pictureReading)
		g.wantLeft(5 * time.Second) // the whole time to answer is still there
	})
}

// TestReadyIsNotTrusted: a client can only give up its own wait, once, and
// only the one that goes on now.
func TestReadyIsNotTrusted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		p := g.players
		viewer := join(t, g.r, "Зритель", entity.RoleViewer)
		g.r.Subscribe(viewer)
		g.fails(p[0], entity.Action{Type: entity.ActionReady, Timer: g.waitID()}, "уже начался") // nothing to load yet
		g.pick(0)
		first := g.waitID()
		for _, timer := range []int{0, -1, first - 1, first + 1} {
			g.fails(p[0], entity.Action{Type: entity.ActionReady, Timer: timer}, "уже начался")
		}
		g.ready(p[0])
		for range 5 {
			g.fails(p[0], entity.Action{Type: entity.ActionReady, Timer: first}, "уже начался")
			g.fails(viewer, entity.Action{Type: entity.ActionReady, Timer: first}, "уже начался")
		}
		if g.r.View(viewer).Loading.Needed {
			t.Error("a viewer is asked to report")
		}
		g.wantLoading("Ведущий", "Игрок2", "Игрок3")

		// Those late for the question say nothing about its answer.
		g.ok(g.host, entity.Action{Type: entity.ActionSkip})
		g.fails(p[1], entity.Action{Type: entity.ActionReady, Timer: first}, "уже начался")
		g.wantLoading("Ведущий", "Игрок1", "Игрок2", "Игрок3")
	})
}

func TestPeopleComeAndGoDuringWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := loadingGame(t, "")
		p := g.players
		g.pick(0)
		g.ready(p[0], p[1], p[2])

		off[g.host]() // the clock does not start the moment a page is refreshed
		wait(refreshGrace - time.Millisecond)
		g.wantLoading("Ведущий")
		wait(time.Millisecond)
		g.wantStarted(pictureReading)

		// A refreshed page has to load the picture again, even if the old one had it.
		g.r.Subscribe(g.host)
		g.ok(g.host, entity.Action{Type: entity.ActionSkip})
		g.ready(g.host, p[1], p[2])
		off[p[1]]()
		wait(time.Second)
		_, leave := g.r.Subscribe(p[1])
		g.ready(p[0])
		g.wantLoading("Игрок2")
		wait(refreshGrace)
		g.wantLoading("Игрок2")
		if !g.r.View(p[1]).Loading.Needed {
			t.Error("the refreshed page is not asked to report")
		}

		// Nobody waits for a player the showman has freed from the table.
		g.free(1)
		g.wantStarted(8 * time.Second)
		leave()
	})
}

func TestNewPlayerIsWaitedFor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		p := g.players
		g.free(2)
		g.pick(0)
		g.ready(p[0], p[1])
		wait(10 * time.Second)
		g.sit(p[2], 2)
		g.ready(g.host)
		g.wantLoading("Игрок3")
		wait(5 * time.Second) // since the beginning, not since they sat down
		g.wantStarted(pictureReading)
	})
}

func TestShowmanBeginsWithoutWaiting(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		g.pick(0)
		begin := entity.Action{Type: entity.ActionBegin, Timer: g.waitID()}
		g.fails(g.players[0], begin, "только ведущий")
		g.ok(g.host, begin)
		g.wantStarted(pictureReading)
		wait(time.Second)
		g.fails(g.host, begin, "уже начался") // pressed twice: the question goes on
		g.wantLeft(pictureReading - time.Second)
	})
}

func TestPauseHoldsWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := loadingGame(t, "")
		p := g.players
		g.pick(0)
		g.ready(g.host, p[0])
		wait(5 * time.Second)
		g.pause()
		wait(time.Hour)
		g.ready(p[1]) // files go on loading
		g.wantLoading("Игрок3")
		g.resume()
		wait(9 * time.Second)
		g.wantLoading("Игрок3")
		g.pause()
		g.ready(p[2])
		g.wantLoading() // ready, but it is a pause
		off[p[0]]()
		wait(time.Minute)
		g.wantLoading()
		g.resume()
		g.wantStarted(pictureReading)
	})
}

func TestWrittenWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := loadingGame(t, entity.QForAll)
		p := g.players
		g.pick(0)
		g.fails(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer}, "ещё загружается")
		g.fails(g.host, entity.Action{Type: entity.ActionNext}, "ещё загружается")
		g.ready(g.host, p[0], p[1])
		off[p[2]]()
		wait(refreshGrace)
		g.wantStarted(pictureReading + 30*time.Second)
		g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
		wait(pictureReading + 30*time.Second)
		g.wantPhase(entity.PhaseWrittenJudge)
		if g.r.View(g.host).Loading != nil {
			t.Error("the judge is made to wait")
		}
	})
}

func TestFinalWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 2, plain(1), 1)
		g.with(func(r *Room) {
			r.cfg.FinalTime, r.cfg.AnswerShowTime = 45*time.Second, 5*time.Second
			q := &r.rounds()[1].Themes[0].Questions[0]
			*q = withMedia(*q)
		})
		g.setScores(500, 300)
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		if v := g.r.View(g.players[0]); v.Phase != entity.PhaseFinalStake || v.Question != nil || v.Loading != nil {
			t.Errorf("before the stakes are made: %+v", v)
		}
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		g.fails(g.host, entity.Action{Type: entity.ActionNext}, "ещё загружается") // the second press of the same button
		g.ready(g.host, g.players[0], g.players[1])
		g.wantStarted(pictureReading + 45*time.Second)
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		for i := range g.players {
			g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: i, Correct: true})
		}
		g.wantLoading("Ведущий", "Игрок1", "Игрок2")
		g.ready(g.host, g.players[0], g.players[1])
		g.wantStarted(8 * time.Second)
		wait(8 * time.Second)
		g.wantPhase(entity.PhaseGameOver)
	})
}

// TestAnswerScreenWaits: the answer itself is shown at once, its time starts
// with the picture, and the showman need not wait for it.
func TestAnswerScreenWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		g.pick(0)
		g.ok(g.host, entity.Action{Type: entity.ActionSkip})
		if v := g.r.View(g.players[0]); len(v.Question.Right) == 0 || len(v.Question.AnswerContent) != 2 {
			t.Errorf("answer during the wait: %+v", v.Question)
		}
		wait(12 * time.Second)
		g.ready(g.host, g.players[0], g.players[1], g.players[2])
		g.wantStarted(8 * time.Second)
		wait(8 * time.Second)
		g.wantPhase(entity.PhaseChoose)

		g.pick(secondPick)
		g.ok(g.host, entity.Action{Type: entity.ActionSkip})
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		if g.phase() == entity.PhaseAnswer {
			t.Error("the showman has to wait for the picture of the answer")
		}
	})
}

// TestNothingToWaitFor: text, HTML, files missing from the pack and an empty
// table do not delay a question at all.
func TestNothingToWaitFor(t *testing.T) {
	t.Parallel()
	for name, items := range map[string][]entity.Item{
		"text":         {{Value: "Вопрос?"}},
		"html":         {{Type: entity.ItemHTML, Value: "https://example.com/"}},
		"missing file": {{Type: entity.ItemImage, Value: "none.png", IsRef: true}},
		"no address":   {{Type: entity.ItemImage}},
		"empty":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				q := question(100, "")
				q.Params[0].Items = items
				g, _ := onlineGame(t, 2, []entity.Question{q}, 0)
				g.pick(0)
				g.wantStarted(readingTime(items))
				g.ok(g.host, entity.Action{Type: entity.ActionSkip})
				g.wantStarted(time.Hour)
			})
		})
	}
	t.Run("nobody online", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			g := newGame(t, 2, []entity.Question{withMedia(question(100, ""))}, 0)
			g.pick(0)
			g.wantStarted(pictureReading)
		})
	})
}

// TestNothingSentBeforeChoice: until a question is on, nobody is told what to load.
func TestNothingSentBeforeChoice(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{entity.QSecret, entity.QStake} {
		synctest.Test(t, func(t *testing.T) {
			g, _ := loadingGame(t, kind)
			check := func(when string) {
				t.Helper()
				for _, c := range append([]*Client{g.host}, g.players...) {
					data, err := json.Marshal(g.r.View(c))
					if err != nil {
						t.Fatal(err)
					}
					if bytes.Contains(data, []byte(pictureURL)) || bytes.Contains(data, []byte(`"loading"`)) {
						t.Errorf("%s, %s: %s is sent the picture", kind, when, c.Name)
					}
				}
			}
			check("on the board")
			g.pick(0)
			check("before the question")
		})
	}
}

// TestRestoredWait: after a restart everybody loads the media again and the
// wait goes on from where it was.
func TestRestoredWait(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kind  string
		moves []entity.Action
		full  time.Duration
	}{
		"question": {"", nil, pictureReading},
		"written":  {entity.QForAll, nil, pictureReading + 30*time.Second},
		"answer":   {"", []entity.Action{{Type: entity.ActionSkip}}, 8 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g, _ := loadingGame(t, c.kind)
				g.pick(0)
				for _, a := range c.moves {
					g.ok(g.host, a)
				}
				all := func() []*Client { return append([]*Client{g.host}, g.players...) }
				g.ready(g.host, g.players[0])
				wait(5 * time.Second)
				id, data := g.waitID(), g.save()

				g.restore(data)
				g.connect()
				if g.waitID() != id {
					t.Error("the wait has another number")
				}
				g.wantLoading("Ведущий", "Игрок1", "Игрок2", "Игрок3")
				g.ready(all()[1:]...)
				g.resume()
				wait(9 * time.Second)
				g.wantLoading("Ведущий")
				wait(time.Second)
				g.wantStarted(c.full)

				g.restore(data)
				g.connect()
				g.ready(all()...)
				g.resume()
				g.wantStarted(c.full)
			})
		})
	}
}

// TestSaveWithoutWait: in a save of the version before the wait the clock of a
// question with a picture is already going, and it goes on.
func TestSaveWithoutWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := loadingGame(t, "")
		g.pick(0)
		g.ok(g.host, entity.Action{Type: entity.ActionBegin, Timer: g.waitID()})
		wait(time.Second)
		data := g.save()
		if bytes.Contains(data, []byte("loading")) {
			t.Fatalf("not what the old version wrote: %s", data)
		}
		g.restore(data)
		g.connect()
		g.wantStarted(pictureReading - time.Second)
		g.resume()
		wait(pictureReading - time.Second)
		if !g.r.View(g.host).Question.ButtonsOpen {
			t.Error("the buttons have not opened")
		}
	})
}
