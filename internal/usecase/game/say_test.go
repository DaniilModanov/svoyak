package game

import (
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
)

// An answer sent in time waits for the showman, however long that takes.

const sentText = "Каир"

func say(text string) entity.Action { return entity.Action{Type: entity.ActionSay, Text: text} }

// oralGame has player 0 answering the first question with 20 seconds to go.
func oralGame(t *testing.T, kind string, manual bool) (g *game, off map[*Client]func()) {
	t.Helper()
	g, off = onlineGame(t, 2, []entity.Question{question(200, kind), question(100, "")}, 0)
	g.with(func(r *Room) {
		r.cfg.AnswerTime = 20 * time.Second
		r.cfg.ManualAnswer = manual
	})
	g.setScores(1000, 500)
	g.pick(0)
	switch kind {
	case entity.QSecret: // the only one it can be given to is the other player
		g.setChooser(1)
		g.with(func(r *Room) { r.offerSecret() })
	case entity.QStake:
		g.ok(g.players[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 300})
		g.ok(g.players[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidPass})
	}
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	if g.answerer() < 0 {
		g.ok(g.players[0], entity.Action{Type: entity.ActionBuzz})
	}
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}
	return g, off
}

// wantWaiting: the answer is there for everyone to see, nobody is fined, and
// no clock is running.
func (g *game) wantWaiting() {
	g.t.Helper()
	g.wantPhase(entity.PhaseQuestion)
	g.wantScores(1000, 500)
	for _, c := range append([]*Client{g.host}, g.players...) {
		v := g.r.View(c)
		if v.Question.Spoken != sentText || v.Question.Answerer != 0 {
			g.t.Fatalf("%s sees %q of %d", c.Name, v.Question.Spoken, v.Question.Answerer)
		}
		if v.Deadline != 0 || v.DeadlineDur != 0 || v.TimeLeft != 0 || v.CanAddTime {
			g.t.Fatalf("the timer is still shown: %d of %d ms", v.Deadline, v.DeadlineDur)
		}
	}
}

// wantNotLate: the log must not blame the player for being late.
func (g *game) wantNotLate() {
	g.t.Helper()
	for _, e := range g.r.View(g.host).Feed {
		if e.Text == player1+" не успевает ответить" {
			g.t.Fatal("the log says the player was late")
		}
	}
}

// TestSentAnswerJudgedLate: with every kind of question for the button or for
// one player, and with both settings of the timer.
func TestSentAnswerJudgedLate(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kind  string
		price int
	}{
		"button":  {"", 200},
		"secret":  {entity.QSecret, 200},
		"auction": {entity.QStake, 300},
		"no risk": {entity.QNoRisk, 400},
	} {
		for _, manual := range []bool{false, true} {
			for _, right := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, manual %v, right %v", name, manual, right), func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						g, _ := oralGame(t, c.kind, manual)
						wait(20*time.Second - time.Millisecond)
						g.ok(g.players[0], say(sentText))
						wait(time.Hour)
						g.wantWaiting()
						g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: right})
						g.wantNotLate()

						want := ResultView{Place: 1, Name: player1, Score: 1000 + c.price, Right: 1, Edits: 1000}
						if right {
							want.BestRound, want.BestQuestion = inFirst(c.price), inTheme(c.price)
						} else {
							want.Score, want.Right, want.Wrong = 1000-c.price, 0, 1
							if c.kind == entity.QNoRisk {
								want.Score = 1000
							}
						}
						g.wantScores(want.Score, 500)
						g.wantResults(want, ResultView{Place: 2, Name: player2, Score: 500, Edits: 500})
					})
				})
			}
		}
	}
}

// After a late "wrong" the others get their chance, with the whole time for it.
func TestSentAnswerJudgedWrongOpensButtons(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := oralGame(t, "", false)
		g.ok(g.players[0], say(sentText))
		wait(time.Hour)
		g.ok(g.host, entity.Action{Type: entity.ActionJudge})
		g.wantLeft(time.Hour)
		if v := g.r.View(g.players[1]); !v.Question.ButtonsOpen || v.Question.Spoken != "" {
			t.Fatalf("question = %+v", v.Question)
		}
		g.ok(g.players[1], entity.Action{Type: entity.ActionBuzz})
		wait(20 * time.Second) // sent nothing: fined as before
		g.wantScores(800, 300)
	})
}

func TestSentAnswerIsFinal(t *testing.T) {
	t.Parallel()
	g, _ := oralGame(t, "", false)
	p := g.players
	timer := g.r.View(p[0]).TimerID
	g.fails(p[0], say(" \t "), "Напишите ответ")
	g.fails(p[1], say("Чужой"), "не принят")
	g.fails(p[0], entity.Action{Type: entity.ActionSay, Text: "К прошлому вопросу", Timer: timer - 1}, "не принят")
	g.wantLeftRunning()
	g.ok(p[0], entity.Action{Type: entity.ActionSay, Text: sentText, Timer: timer})
	for _, text := range []string{"Другой", sentText, ""} {
		g.fails(p[0], say(text), "уже отправлен")
	}
	g.ok(p[1], entity.Action{Type: entity.ActionBuzz}) // ignored: someone is answering
	g.fails(g.host, entity.Action{Type: entity.ActionAddTime, Timer: timer}, "уже закончился")
	g.wantWaiting()

	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
	g.fails(p[0], say(sentText), "не принят")
	g.fails(g.host, entity.Action{Type: entity.ActionJudge, Correct: true}, "недоступно")
	g.wantScores(1200, 500)
}

// wantLeftRunning: nothing that was refused has stopped the clock.
func (g *game) wantLeftRunning() {
	g.t.Helper()
	if v := g.r.View(g.host); v.Deadline == 0 || v.Question.Spoken != "" {
		g.t.Fatalf("view = %+v", v)
	}
}

// ---- nobody to judge ----

// TestSentAnswerWithoutShowman: the showman is away before or after the answer
// is sent. It waits for them, and then for whoever takes their place.
func TestSentAnswerWithoutShowman(t *testing.T) {
	t.Parallel()
	sends := func(g *game, _ func()) { g.ok(g.players[0], say(sentText)) }
	leaves := func(_ *game, off func()) { off() }
	for order, moves := range map[string][]func(g *game, off func()){
		"away before": {leaves, sends},
		"away after":  {sends, leaves},
	} {
		for who, comes := range map[string]func(g *game) *Client{"returns": showmanReturns, "replaced": showmanReplaced} {
			t.Run(order+", "+who, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					g, off := oralGame(t, "", false)
					for _, move := range moves {
						move(g, off[g.host])
					}
					wait(awayTime - time.Second)
					g.wantWaiting()
					g.ok(comes(g), entity.Action{Type: entity.ActionJudge, Correct: true})
					g.wantScores(1200, 500)
				})
			})
		}
	}
}

func showmanReturns(g *game) *Client {
	g.r.Subscribe(g.host)
	return g.host
}

func showmanReplaced(g *game) *Client {
	wait(time.Hour)
	g.wantWaiting()
	c := join(g.t, g.r, "Сменщик", entity.RoleShowman)
	if v := g.r.View(c); v.Question.Spoken != sentText || v.Question.Right == nil {
		g.t.Fatalf("the new showman sees %+v", v.Question)
	}
	return c
}

// The one who answered takes over as the showman: they may not judge themselves.
func TestSentAnswerAuthorBecomesShowman(t *testing.T) {
	t.Parallel()
	for kind, phase := range map[string]entity.Phase{"": entity.PhaseQuestion, entity.QForYourself: entity.PhaseAnswer} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g, off := oralGame(t, kind, false)
				g.ok(g.players[0], say(sentText))
				off[g.host]()
				wait(awayTime)
				g.ok(g.players[0], entity.Action{Type: entity.ActionSeat, Role: entity.RoleShowman})
				g.fails(g.players[0], entity.Action{Type: entity.ActionJudge, Correct: true}, "недоступно")
				g.wantPhase(phase)
				g.with(func(r *Room) {
					if r.timer == nil {
						t.Error("nothing moves the game on")
					}
				})
			})
		})
	}
}

// ---- the player leaves ----

// The answer outlives the timeout: the seat waits for the verdict, no longer.
func TestSentAnswerOutlivesItsAuthor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := oralGame(t, "", false)
		p := g.players[0]
		g.ok(p, say(sentText))
		off[p]()
		wait(2 * awayTime)
		g.wantSeat(p, 0)
		g.wantWaiting()
		g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
		g.wantSeat(p, -1)
		if l := g.r.View(p).Me.Left; l == nil || l.Score != 1200 {
			t.Fatalf("left = %+v", l)
		}
	})
}

func TestSentAnswerAuthorFreedByHand(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := oralGame(t, "", false)
		g.ok(g.players[0], say(sentText))
		wait(time.Hour)
		g.free(0)
		g.wantLeft(time.Hour) // the buttons are open for the other one
		g.ok(g.players[1], entity.Action{Type: entity.ActionBuzz})
		if v := g.r.View(g.host); v.Question.Spoken != "" || v.Question.Answerer != 1 {
			t.Fatalf("question = %+v", v.Question)
		}
		if l := g.r.View(g.players[0]).Me.Left; l == nil || l.Score != 1000 {
			t.Fatalf("left = %+v", l)
		}
	})
}

// ---- pause and restart ----

func TestSentAnswerOnPause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := oralGame(t, "", false)
		g.pause()
		g.fails(g.players[0], say(sentText), "на паузе") // the player may send it afterwards
		g.resume()
		g.ok(g.players[0], say(sentText))
		g.pause()
		g.fails(g.host, entity.Action{Type: entity.ActionJudge}, "на паузе")
		wait(time.Hour)
		g.wantWaiting()
		g.resume()
		wait(time.Hour)
		g.wantWaiting()
		g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
		g.wantScores(1200, 500)
	})
}

// TestSentAnswerRestored: also from a save of a version in which the timer
// went on after the answer.
func TestSentAnswerRestored(t *testing.T) {
	t.Parallel()
	for name, timer := range map[string]*entity.SavedCountdown{
		"this version": nil,
		"with a timer": {Full: 20 * time.Second, Rest: time.Second},
		"time was up":  {Full: 20 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g, _ := oralGame(t, "", false)
				g.ok(g.players[0], say(sentText))
				s, _ := g.r.Save(-1)
				if s.Timer != nil {
					t.Fatalf("saved timer = %+v", s.Timer)
				}
				s.Timer = timer
				data, err := json.Marshal(s) //nolint:gosec // G117: токены в сохранении нужны, это тест
				if err != nil {
					t.Fatal(err)
				}
				g.restore(data)
				g.connect()
				g.wantWaiting()
				g.resume()
				wait(time.Hour)
				g.wantWaiting()
				g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
				g.wantScores(1200, 500)
			})
		})
	}
}

// ---- the last moment ----

// TestAnswerSentAsTimeRunsOut: whoever gets the lock first wins. Either the
// answer waits and costs nothing, or the player is late and the answer is not
// taken; never both.
func TestAnswerSentAsTimeRunsOut(t *testing.T) {
	t.Parallel()
	const answerTime = 200 * time.Microsecond
	sent, late := 0, 0
	for i := range 400 {
		g := newGame(t, 2, plain(1), 0)
		_, off := g.r.Subscribe(g.host)
		g.with(func(r *Room) { r.cfg.AnswerTime = answerTime })
		g.pick(0)
		g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
		g.ok(g.players[0], entity.Action{Type: entity.ActionBuzz})
		time.Sleep(answerTime * time.Duration(i%5) / 4)
		err := g.r.Do(g.players[0], say(sentText))
		time.Sleep(3 * answerTime) // a late timer must not touch an answer that was taken
		q := g.r.View(g.host).Question
		if err == nil {
			sent++
			g.wantScores(0, 0)
			g.wantNotLate()
			if q.Spoken != sentText || q.Answerer != 0 {
				t.Fatalf("taken, but the showman sees %+v", q)
			}
		} else {
			late++
			g.wantScores(-100, 0)
			if q.Spoken != "" || q.Answerer != -1 {
				t.Fatalf("refused (%v), but the showman sees %+v", err, q)
			}
		}
		off()
		g.r.Close()
	}
	t.Logf("in time %d, late %d", sent, late)
}

// TestFiredTimerSparesSentAnswer is that race made certain: the timer has
// fired, but the answer gets the lock first.
func TestFiredTimerSparesSentAnswer(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(1), 0)
	g.pick(0)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	g.with(func(r *Room) {
		r.cfg.AnswerTime = time.Millisecond
		r.beginAnswer(0)
		time.Sleep(20 * time.Millisecond) // the timer goroutine waits for the lock
		if err := r.onSay(actor{client: g.players[0], seat: 0}, say(sentText)); err != nil {
			t.Error(err)
		}
	})
	time.Sleep(20 * time.Millisecond)
	g.wantScores(0, 0)
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
	g.wantScores(100, 0)
}
