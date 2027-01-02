package game

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
)

const awayTime = 5 * time.Minute

// onlineGame is newGame with everyone connected; off[c] drops c's connection.
// It runs in a synctest bubble, where time is fake.
func onlineGame(t *testing.T, players int, qs []entity.Question, finalThemes int,
) (g *game, off map[*Client]func()) {
	t.Helper()
	g = newGame(t, players, qs, finalThemes)
	g.with(func(r *Room) { r.cfg.OfflineTimeout = awayTime })
	off = map[*Client]func(){}
	for _, c := range append([]*Client{g.host}, g.players...) {
		_, off[c] = g.r.Subscribe(c)
	}
	return g, off
}

// wait lets d pass and the timers that expired by then finish.
func wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func (g *game) free(seat int) {
	g.t.Helper()
	g.ok(g.host, entity.Action{Type: entity.ActionFreeSeat, Seat: seat, Name: g.players[seat].Name, Online: true})
}

func (g *game) sit(c *Client, seat int) {
	g.t.Helper()
	g.ok(c, entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer, Seat: seat})
}

func (g *game) wantSeat(c *Client, want int) {
	g.t.Helper()
	if got := g.seat(c); got != want {
		g.t.Fatalf("%s: seat %d, want %d", c.Name, got, want)
	}
}

func (g *game) wantChooser(want int) {
	g.t.Helper()
	g.with(func(r *Room) {
		if r.chooser != want {
			g.t.Fatalf("chooser = %d, want %d", r.chooser, want)
		}
	})
}

func plain(n int) []entity.Question { return slices.Repeat([]entity.Question{question(100, "")}, n) }

// ---- timeout ----

func TestReturnInTimeKeepsSeat(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(2), 0)
		p := g.players
		g.setScores(300, 0)

		// Gone almost up to the timeout, several times: it counts from the last one.
		for range 3 {
			off[p[0]]()
			wait(awayTime - time.Millisecond)
			s := g.r.View(g.host).Seats[0]
			if s.Online || s.FreesAt != time.Now().Add(time.Millisecond).UnixMilli() {
				t.Fatalf("the showman sees online = %v, freesAt = %d", s.Online, s.FreesAt)
			}
			_, off[p[0]] = g.r.Subscribe(p[0])
			if s := g.r.View(g.host).Seats[0]; !s.Online || s.FreesAt != 0 {
				t.Fatalf("after return: online = %v, freesAt = %d", s.Online, s.FreesAt)
			}
		}
		wait(2 * awayTime)
		g.wantSeat(p[0], 0)
		g.wantScores(300, 0)
		g.wantChooser(0)

		// One of two tabs closed is not leaving.
		_, second := g.r.Subscribe(p[0])
		off[p[0]]()
		wait(2 * awayTime)
		g.wantSeat(p[0], 0)
		second()
		wait(awayTime)
		g.wantSeat(p[0], -1)
	})
}

func TestReturnAfterTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(2), 0)
		p := g.players
		g.setScores(300, 700)
		off[p[0]]()
		wait(awayTime)
		if s := g.r.View(g.host).Seats[0]; !s.Empty {
			t.Fatalf("seat = %+v, want empty", s)
		}
		g.wantChooser(1)
		g.wantPhase(entity.PhaseChoose)

		// Back with the same token: a viewer who is told what happened.
		c := g.r.ClientByToken(p[0].Token)
		_, unsubscribe := g.r.Subscribe(c)
		defer unsubscribe()
		me := g.r.View(c).Me
		if me.Role != entity.RoleViewer || me.Left == nil || *me.Left != (LeftView{Role: entity.RolePlayer, Score: 300}) {
			t.Fatalf("me = %+v, left = %+v", me, me.Left)
		}
		g.sit(c, 0)
		g.wantScores(300, 700)
		if me := g.r.View(c).Me; me.Left != nil {
			t.Fatalf("seated, but still told of the lost place: %+v", me.Left)
		}
		wait(2 * awayTime)
		g.wantSeat(c, 0)
	})
}

// The seat goes to someone else, who starts from zero and inherits nothing.
func TestFreedSeatTakenByNewcomer(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	g.setScores(300, 700)
	g.pick(0)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	g.ok(g.players[0], entity.Action{Type: entity.ActionBuzz})
	g.free(0)
	newcomer := join(t, g.r, "Новый", entity.RolePlayer)
	g.wantSeat(newcomer, 0)
	g.wantScores(0, 700)
	if a := g.answerer(); a != -1 {
		t.Fatalf("answerer = %d, want nobody", a)
	}
	if me := g.r.View(g.players[0]).Me; me.Role != entity.RoleViewer || !me.Left.ByShowman {
		t.Fatalf("me = %+v", me)
	}
	g.fails(g.players[0], entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer, Seat: 0}, "занято")
}

// Someone who was let in but never opened the stream does not hold a seat either.
func TestNeverConnected(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := testRoom()
		defer r.Close()
		c := join(t, r, "Аня", entity.RolePlayer)
		wait(entity.DefaultConfig().OfflineTimeout)
		if info := r.Info(); info.Players != 0 {
			t.Fatalf("players = %d, want 0", info.Players)
		}
		if err := r.Do(c, entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer, Seat: 1}); err != nil {
			t.Fatal(err)
		}
	})
}

// The score of the last game is not carried into the next one.
func TestSavedScoreIsForThisGameOnly(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	g.setScores(300, 700)
	g.free(0)
	g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
	g.wantPhase(entity.PhaseGameOver)
	g.ok(g.host, entity.Action{Type: entity.ActionRestart})
	g.sit(g.players[0], 0)
	g.ok(g.host, entity.Action{Type: entity.ActionStart})
	g.wantScores(0, 0)
}

// Results stay on screen after players close the page; the next game does not
// wait for them.
func TestResultsKeepPlayersWhoLeft(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(1), 0)
		g.setScores(300, 700)
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
		g.wantPhase(entity.PhaseGameOver)
		off[g.players[1]]()
		wait(2 * awayTime)
		g.wantScores(300, 700)
		g.wantSeat(g.players[1], 1)
		g.ok(g.host, entity.Action{Type: entity.ActionRestart})
		g.wantSeat(g.players[1], -1)
		g.wantSeat(g.players[0], 0)
	})
}

// ---- by hand ----

func TestFreeSeatByHand(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	p := g.players
	viewer := join(t, g.r, "Зритель", entity.RoleViewer)
	free := entity.Action{Type: entity.ActionFreeSeat, Seat: 1, Name: p[1].Name}
	g.fails(p[0], free, "только ведущий")
	g.fails(p[1], free, "только ведущий")
	g.fails(viewer, free, "только ведущий")
	g.fails(g.host, entity.Action{Type: entity.ActionFreeSeat, Seat: 7, Name: p[1].Name}, "Нет такого игрока")
	g.fails(g.host, entity.Action{Type: entity.ActionFreeSeat, Seat: -1}, "Нет такого игрока")
	g.fails(g.host, entity.Action{Type: entity.ActionFreeSeat, Seat: 1, Name: p[0].Name}, "уже нет")

	// Came back while the showman was looking at the question.
	_, off := g.r.Subscribe(p[1])
	defer off()
	g.fails(g.host, free, "уже вернулся")
	g.wantSeat(p[1], 1)
	free.Online = true
	g.ok(g.host, free)
	g.wantSeat(p[1], -1)
	g.fails(g.host, free, "Нет такого игрока")
}

// The creator of the room is not the showman and may not free seats.
func TestCreatorMayNotFreeSeats(t *testing.T) {
	t.Parallel()
	r := testRoom()
	t.Cleanup(r.Close)
	creator := join(t, r, "Создатель", entity.RolePlayer)
	g := &game{t: t, r: r, host: join(t, r, "Ведущий", entity.RoleShowman), players: []*Client{creator}}
	g.fails(creator, entity.Action{Type: entity.ActionFreeSeat, Name: creator.Name}, "только ведущий")
	g.free(0)
	g.wantSeat(creator, -1)
}

// ---- in the middle of a game ----

func TestLeaveWhileAnswering(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, plain(2), 0)
	p := g.players
	g.setScores(300, 0, 0)
	g.pick(0)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	g.ok(p[0], entity.Action{Type: entity.ActionBuzz})
	g.free(0)

	// Not a mistake: the score is kept, and the others may answer.
	if left := g.r.View(p[0]).Me.Left; left.Score != 300 {
		t.Fatalf("score = %d, want 300", left.Score)
	}
	g.wantPhase(entity.PhaseQuestion)
	g.ok(p[1], entity.Action{Type: entity.ActionBuzz})
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d, want 1", a)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})

	// Leaving is not a second chance to answer the same question.
	g.free(1)
	g.sit(p[1], 0)
	g.fails(p[1], entity.Action{Type: entity.ActionBuzz}, "уже отвечали")
	g.wantScores(-100)
}

func TestLeaveWithQuestionOfOnesOwn(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{entity.QNoRisk, entity.QForYourself} {
		for _, answering := range []bool{false, true} {
			g := newGame(t, 2, []entity.Question{question(100, kind), question(200, "")}, 0)
			g.pick(0)
			if answering {
				g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
			}
			g.free(0)
			g.wantPhase(entity.PhaseAnswer)
			g.ok(g.host, entity.Action{Type: entity.ActionNext})
			g.wantPhase(entity.PhaseChoose)
			g.wantChooser(1)
		}
	}
}

func TestLeaveWithSecret(t *testing.T) {
	t.Parallel()
	secret := []entity.Question{question(300, entity.QSecret, numberSet(100, 500, 100)), question(100, "")}

	// The one giving it away: the next chooser gives it.
	g := newGame(t, 4, secret, 0)
	g.setScores(0, 500, 200, 900)
	g.pick(0)
	g.free(0)
	g.wantPhase(entity.PhaseSecretTransfer)
	g.wantChooser(2)
	g.fails(g.players[2], entity.Action{Type: entity.ActionTransfer, Seat: 0}, "нельзя")
	g.ok(g.players[2], entity.Action{Type: entity.ActionTransfer, Seat: 1})

	// The recipient choosing the price: it is given to someone else, and the
	// only one left to take it gets it at once.
	g.wantPhase(entity.PhaseSecretPrice)
	g.free(1)
	g.wantPhase(entity.PhaseSecretPrice)
	g.with(func(r *Room) {
		if r.sec.recipient != 3 {
			t.Fatalf("recipient = %d, want 3", r.sec.recipient)
		}
	})
	g.free(2) // someone else leaving changes nothing for the recipient
	g.wantPhase(entity.PhaseSecretPrice)
	g.ok(g.players[3], entity.Action{Type: entity.ActionSecretPrice, Amount: 400})

	// The recipient about to answer: there is nobody else to.
	g.wantPhase(entity.PhaseQuestion)
	g.free(3)
	g.wantPhase(entity.PhaseAnswer)
}

func TestLastPlayerLeavesWithSecret(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(300, entity.QSecret, numberSet(100, 500, 100)), question(1, "")}, 0)
	g.pick(0)
	g.wantPhase(entity.PhaseSecretPrice)
	g.free(1)
	g.free(0)
	g.wantPhase(entity.PhaseAnswer)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseChoose)

	// An empty table does not waste questions, and the first to sit down chooses.
	g.fails(g.host, entity.Action{Type: entity.ActionPick, Question: 1}, "хотя бы один игрок")
	g.sit(g.players[1], 1)
	g.wantChooser(1)
	g.ok(g.players[1], entity.Action{Type: entity.ActionPick, Question: 1})
}

func TestLeaveAuction(t *testing.T) {
	t.Parallel()
	start := func() *game {
		g := newGame(t, 3, []entity.Question{question(100, entity.QStake)}, 0)
		g.setScores(1000, 900, 800)
		g.pick(0)
		return g
	}
	want := func(g *game, turn, leader, amount int) {
		t.Helper()
		g.wantPhase(entity.PhaseAuction)
		if a := g.r.View(g.host).Auction; a.Turn != turn || a.Leader != leader || a.Amount != amount {
			t.Fatalf("auction = %+v, want turn %d, leader %d, amount %d", a, turn, leader, amount)
		}
	}
	raise := func(g *game, seat, amount int) {
		t.Helper()
		g.ok(g.players[seat], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: amount})
	}

	g := start() // before the first bid: the new chooser opens
	g.free(0)
	want(g, 2, -1, 100)

	g = start() // on their turn: a pass
	raise(g, 0, 300)
	g.free(1)
	want(g, 2, 0, 300)
	g.free(2) // nobody to outbid the leader
	g.wantPhase(entity.PhaseQuestion)
	if p := g.price(); p != 300 {
		t.Fatalf("price = %d, want 300", p)
	}

	g = start() // the leader: their bid is void, the auction starts over
	raise(g, 0, 300)
	raise(g, 1, 850)
	g.free(1)
	want(g, 0, -1, 100)

	g = start() // neither: nothing changes
	raise(g, 0, 300)
	g.free(2)
	want(g, 1, 0, 300)

	g.free(0)
	want(g, 1, -1, 100)
	g.free(1)
	g.wantPhase(entity.PhaseAnswer)
}

func TestLeaveWritten(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(100, entity.QForAll), question(100, entity.QForAll)}, 0)
	p := g.players
	g.pick(0)
	g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
	g.ok(p[1], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
	g.free(2) // the only one still writing
	g.wantPhase(entity.PhaseWrittenJudge)
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 0, Correct: true})
	g.free(1) // the only one still to be judged
	g.wantPhase(entity.PhaseAnswer)
	g.wantScores(100)

	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.pick(1)
	g.wantPhase(entity.PhaseWritten)
	g.free(0)
	g.wantPhase(entity.PhaseAnswer)
}

// The timeout does not take away an answer already given: nobody is waiting
// for the player, only for the showman.
func TestWrittenAnswerOutlivesTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(1), 1)
		p := g.players
		g.setScores(500, 300)
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		g.ok(p[0], entity.Action{Type: entity.ActionStake, Amount: 500})
		g.ok(p[1], entity.Action{Type: entity.ActionStake, Amount: 300})
		g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
		off[p[0]]()
		wait(awayTime)
		g.wantSeat(p[0], 0)
		g.wantPhase(entity.PhaseWritten)

		// Someone who has not answered does lose the seat.
		off[p[1]]()
		wait(awayTime)
		g.wantSeat(p[1], -1)
		g.wantPhase(entity.PhaseWrittenJudge)
		g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 0, Correct: true})
		g.wantPhase(entity.PhaseAnswer)
		g.wantScores(1000)
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		g.wantPhase(entity.PhaseGameOver)
		g.wantScores(1000)
	})
}

func TestLeaveFinal(t *testing.T) {
	t.Parallel()
	start := func(themes int) *game {
		g := newGame(t, 3, plain(1), themes)
		g.setScores(500, 300, 400)
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		return g
	}
	turn := func(g *game, want int) {
		t.Helper()
		g.wantPhase(entity.PhaseFinalRemove)
		if v := g.r.View(g.host).Final; v.Turn != want || !slices.Contains(v.Participants, want) {
			t.Fatalf("final = %+v, want turn %d", v, want)
		}
	}

	g := start(4)
	turn(g, 1)
	g.free(1)
	turn(g, 2)
	g.free(2) // the last in the order: back to the first
	turn(g, 0)
	g.sit(g.players[2], 2) // back at the table, but not in the final
	g.fails(g.players[2], entity.Action{Type: entity.ActionRemoveTheme, Theme: 0}, "не ваш ход")
	g.free(0)
	g.wantPhase(entity.PhaseGameOver)

	g = start(1)
	g.wantPhase(entity.PhaseFinalStake)
	g.ok(g.players[0], entity.Action{Type: entity.ActionStake, Amount: 500})
	g.ok(g.players[1], entity.Action{Type: entity.ActionStake, Amount: 300})
	g.free(2) // the only one yet to stake
	g.wantPhase(entity.PhaseWritten)
	g.ok(g.players[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
	g.free(1)
	g.wantPhase(entity.PhaseWrittenJudge)
	g.free(0)
	g.wantPhase(entity.PhaseAnswer)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseGameOver)
}

// The turn goes to someone who is there, not just to the lowest score.
func TestTurnGoesToOnlinePlayer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 3, plain(2), 0)
		g.setScores(0, 100, 500)
		off[g.players[1]]()
		g.free(0)
		g.wantChooser(2)
	})
}

// ---- the showman ----

func TestShowmanLeaves(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, []entity.Question{question(100, entity.QForAll), question(100, "")}, 0)
		p := g.players
		g.fails(p[0], entity.Action{Type: entity.ActionSeat, Role: entity.RoleShowman}, "Во время игры")
		g.pick(0)
		for _, c := range p {
			g.ok(c, entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
		}
		g.wantPhase(entity.PhaseWrittenJudge)
		off[g.host]()
		wait(awayTime - time.Second)
		if v := g.r.View(p[0]); v.Showman == nil || v.Showman.Online || v.Showman.FreesAt == 0 {
			t.Fatalf("showman = %+v", v.Showman)
		}
		wait(time.Second)
		if v := g.r.View(p[0]); v.Showman != nil || !v.Me.IsHost {
			t.Fatalf("showman = %+v, me = %+v", v.Showman, v.Me)
		}

		// With no viewers around, a player takes over; the seat and the answer go.
		g.ok(p[1], entity.Action{Type: entity.ActionSeat, Role: entity.RoleShowman})
		g.wantSeat(p[1], -1)
		g.ok(p[1], entity.Action{Type: entity.ActionJudgeWritten, Seat: 0, Correct: true})
		g.wantPhase(entity.PhaseAnswer)
		g.wantScores(100)

		// The former one returns to find the place taken.
		_, unsubscribe := g.r.Subscribe(g.host)
		defer unsubscribe()
		if me := g.r.View(g.host).Me; me.Role != entity.RoleViewer || me.IsHost || me.Left.Role != entity.RoleShowman {
			t.Fatalf("me = %+v", me)
		}
		g.fails(g.host, entity.Action{Type: entity.ActionSeat, Role: entity.RoleShowman}, "занято")
	})
}

// Without a showman no question is started, and an answer nobody could judge
// costs nothing.
func TestNoPenaltyWithoutShowman(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(2), 0)
		p := g.players
		g.with(func(r *Room) { r.cfg.AnswerTime = 20 * time.Second })
		g.pick(0)
		g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
		g.ok(p[0], entity.Action{Type: entity.ActionBuzz})
		off[g.host]()
		wait(20 * time.Second)
		g.wantPhase(entity.PhaseAnswer)
		g.wantScores(0, 0)
		wait(awayTime)
		g.with(func(r *Room) { r.afterAnswer() })
		g.fails(p[0], entity.Action{Type: entity.ActionPick, Question: 1}, "Нужен ведущий")

		_, back := g.r.Subscribe(g.host) // the place is still free
		defer back()
		g.ok(p[0], entity.Action{Type: entity.ActionPick, Question: 1})
	})
}

// After the game only the creator or the showman starts a new one. If they are
// one person who has left, somebody else must be able to, whenever they come.
func TestCreatorLeavesAfterGame(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(1), 0)
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
		g.wantPhase(entity.PhaseGameOver)
		for _, disconnect := range off {
			disconnect()
		}
		wait(awayTime)
		_, unsubscribe := g.r.Subscribe(g.players[1])
		defer unsubscribe()
		if !g.r.View(g.players[1]).Me.IsHost {
			t.Fatal("nobody can start a new game")
		}
		g.ok(g.players[1], entity.Action{Type: entity.ActionRestart})
		g.wantPhase(entity.PhaseLobby)
		g.wantSeat(g.players[0], -1)
		g.wantSeat(g.players[1], 1)
	})
}

// ---- races ----

// TestReturnAtTimeout: the player comes back just as the time runs out. Either
// is fine, but not a mix: seated with everything, or a viewer with the score kept.
func TestReturnAtTimeout(t *testing.T) {
	t.Parallel()
	const timeout = 200 * time.Microsecond
	kept, lost := 0, 0
	for i := range 400 {
		g := newGame(t, 2, plain(1), 0)
		c := g.players[0]
		g.setScores(300, 700)
		g.with(func(r *Room) { r.cfg.OfflineTimeout = timeout })
		_, off := g.r.Subscribe(c)
		off()
		time.Sleep(timeout * time.Duration(i%5) / 4)
		_, off = g.r.Subscribe(c)
		me := g.r.View(c).Me
		time.Sleep(3 * timeout) // a late timer must not touch someone who is back
		again := g.r.View(c)
		if again.Me.Role != me.Role {
			t.Fatalf("role changed after the return: %q → %q", me.Role, again.Me.Role)
		}
		switch me.Role {
		case entity.RolePlayer:
			kept++
			if s := again.Seats[0]; !s.IsMe || !s.Online || s.Score != 300 || me.Left != nil || again.Chooser != 0 {
				t.Fatalf("seat = %+v, left = %+v, chooser = %d", s, me.Left, again.Chooser)
			}
		case entity.RoleViewer:
			lost++
			if !again.Seats[0].Empty || me.Left == nil || me.Left.Score != 300 || again.Chooser != 1 {
				t.Fatalf("seat = %+v, left = %+v, chooser = %d", again.Seats[0], me.Left, again.Chooser)
			}
		case entity.RoleShowman:
			t.Fatal("became the showman")
		}
		off()
		g.r.Close()
	}
	t.Logf("kept the seat %d times, lost it %d times", kept, lost)
}

// TestCancelledTimerDoesNothing is the worst case of that race made certain:
// the timer has fired, but the player gets the lock first.
func TestCancelledTimerDoesNothing(t *testing.T) {
	t.Parallel()
	g := newGame(t, 1, plain(1), 0)
	c := g.players[0]
	g.with(func(r *Room) {
		r.cfg.OfflineTimeout = time.Millisecond
		c.setBack()
		r.setAway(c)
		time.Sleep(20 * time.Millisecond) // the timer goroutine waits for the lock
		c.setBack()
		r.cfg.OfflineTimeout = time.Hour
	})
	time.Sleep(20 * time.Millisecond)
	g.wantSeat(c, 0)
}

// TestConcurrentLeaving runs everything at once for the race detector: tabs
// open and close, seats are freed by the timeout and by hand, taken again, and
// views are read as they would be sent.
func TestConcurrentLeaving(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(100, entity.QForAll), question(100, "")}, 3)
	g.with(func(r *Room) { r.cfg.OfflineTimeout = 50 * time.Microsecond })
	g.pick(0)
	_, off := g.r.Subscribe(g.host)
	defer off()
	var wg sync.WaitGroup
	for i, c := range g.players {
		wg.Go(func() { g.comeAndGo(c, i) })
		wg.Go(func() { g.comeAndGo(c, i) })
		wg.Go(func() {
			for range 200 {
				g.try(g.host, entity.Action{Type: entity.ActionFreeSeat, Seat: i, Name: c.Name, Online: true})
			}
		})
	}
	wg.Wait()
	g.with(checkNotStuck(t, "at the end"))
}

// comeAndGo keeps opening and closing a tab, sitting down whenever possible.
func (g *game) comeAndGo(c *Client, seat int) {
	for range 200 {
		_, off := g.r.Subscribe(c)
		v := g.r.View(c)
		if v.Written != nil && len(v.Written.Participants) > len(g.players) {
			g.t.Error("too many participants")
		}
		if v.Me.Role == entity.RoleViewer {
			g.try(c, entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer, Seat: seat})
		}
		off()
	}
}

// try does what the rules may refuse.
func (g *game) try(c *Client, a entity.Action) {
	if err := g.r.Do(c, a); err != nil && strings.Contains(err.Error(), "еизвестн") {
		g.t.Errorf("%+v: %v", a, err)
	}
}

// ---- any order of events ----

// awaited returns the seats the game is waiting for in this phase; ok is false
// if it is waiting for players, and there are none.
func awaited(r *Room) (seats []int, ok bool) {
	switch r.phase {
	case entity.PhaseChoose:
		if len(r.activeSeats()) > 0 { // otherwise it waits for whoever sits down
			seats = []int{r.chooser}
		}
		return seats, true
	case entity.PhaseSecretTransfer:
		return append([]int{r.chooser}, r.sec.candidates...), true
	case entity.PhaseSecretPrice:
		return []int{r.sec.recipient}, true
	case entity.PhaseAuction:
		return []int{r.auc.turn}, true
	case entity.PhaseWritten, entity.PhaseWrittenJudge:
		return r.wr.participants, len(r.wr.participants) > 0
	case entity.PhaseFinalRemove:
		return []int{r.fin.turn}, slices.Contains(r.fin.participants, r.fin.turn)
	case entity.PhaseFinalStake:
		return r.fin.participants, len(r.fin.participants) > 0
	case entity.PhaseLobby, entity.PhaseRoundIntro, entity.PhaseQuestion, entity.PhaseAnswer, entity.PhaseGameOver:
	}
	return nil, true
}

// checkNotStuck: whoever the game is waiting for is at the table.
func checkNotStuck(t *testing.T, when string) func(r *Room) {
	t.Helper()
	return func(r *Room) {
		t.Helper()
		seats, ok := awaited(r)
		if !ok {
			t.Fatalf("%s: %s with nobody to wait for", when, r.phase)
		}
		refs := []int{}
		if r.phase == entity.PhaseAuction {
			refs = append(refs, r.auc.leader)
		}
		if r.phase == entity.PhaseQuestion {
			if r.timer == nil && !r.answerWaits() {
				t.Fatalf("%s: nothing moves the question on: %+v", when, r.cur)
			}
			refs = append(refs, r.cur.fixed, r.cur.answerer)
		}
		for _, i := range refs {
			if i != -1 {
				seats = append(slices.Clone(seats), i)
			}
		}
		for _, i := range seats {
			if !r.validSeat(i) {
				t.Fatalf("%s: %s refers to empty seat %d", when, r.phase, i)
			}
		}
	}
}

// TestLeavingAtAnyMoment plays random games in which players keep leaving and
// coming back, checking after every step that the game waits for no one absent.
func TestLeavingAtAnyMoment(t *testing.T) {
	t.Parallel()
	kinds := []string{
		"", entity.QSecret, entity.QSecretNoQuestion, entity.QStake, entity.QStakeAll,
		entity.QNoRisk, entity.QForAll, entity.QForYourself,
	}
	seen := map[entity.Phase]bool{}
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 22)) //nolint:gosec // G404: воспроизводимая случайность для теста
		qs := make([]entity.Question, 0, len(kinds))
		for _, k := range kinds {
			qs = append(qs, question(100, k, numberSet(100, 300, 100)))
		}
		g := newGame(t, 3, qs, 3)
		for step := range 220 {
			a := randomAction(rng, g)
			who := g.host
			if a.Type == entity.ActionSeat || a.Type == entity.ActionStake || a.Type == entity.ActionWriteAnswer ||
				a.Type == entity.ActionBuzz || a.Type == entity.ActionSay {
				who = g.players[rng.IntN(3)]
			}
			when := fmt.Sprintf("seed %d, step %d, after %+v", seed, step, a)
			if rng.IntN(5) == 0 { // the same, but during a pause
				g.try(g.host, entity.Action{Type: entity.ActionPause})
				g.try(who, a)
				g.with(checkNotStuck(t, when+" on pause"))
				g.with(checkClock(t, when+" on pause"))
				g.try(g.host, entity.Action{Type: entity.ActionResume})
			} else {
				g.try(who, a)
			}
			g.with(checkNotStuck(t, when))
			g.with(checkClock(t, when))
			g.with(checkRecords(t, when))
			if step%10 == 0 {
				g.checkViews()
			}
			seen[g.phase()] = true
		}
		g.r.Close()
	}
	for _, p := range []entity.Phase{
		entity.PhaseChoose, entity.PhaseSecretTransfer, entity.PhaseSecretPrice, entity.PhaseAuction,
		entity.PhaseQuestion, entity.PhaseWritten, entity.PhaseWrittenJudge, entity.PhaseAnswer, entity.PhaseFinalRemove,
		entity.PhaseFinalStake, entity.PhaseGameOver,
	} {
		if !seen[p] {
			t.Errorf("no game got to %q", p)
		}
	}
}

func randomAction(rng *rand.Rand, g *game) entity.Action {
	seat := rng.IntN(len(g.players))
	if rng.IntN(5) == 0 {
		name := g.r.View(g.host).Seats[seat].Name
		return entity.Action{Type: entity.ActionFreeSeat, Seat: seat, Name: name, Online: true}
	}
	if rng.IntN(3) == 0 {
		return entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer, Seat: seat}
	}
	byPhase := map[entity.Phase][]entity.Action{
		entity.PhaseRoundIntro: {{Type: entity.ActionNext}},
		entity.PhaseChoose: {
			{Type: entity.ActionPick, Question: rng.IntN(8)},
			{Type: entity.ActionSetScore, Seat: seat, Amount: 500},
		},
		entity.PhaseSecretTransfer: {{Type: entity.ActionTransfer, Seat: seat}},
		entity.PhaseSecretPrice:    {{Type: entity.ActionSecretPrice, Amount: 200}},
		entity.PhaseAuction: {
			{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 100 * (1 + rng.IntN(5))},
			{Type: entity.ActionBid, Kind: entity.BidPass},
			{Type: entity.ActionBid, Kind: entity.BidAllIn},
		},
		entity.PhaseQuestion: {
			{Type: entity.ActionOpenButtons},
			{Type: entity.ActionBuzz},
			{Type: entity.ActionSay, Text: "x"},
			{Type: entity.ActionJudge, Correct: rng.IntN(2) == 0},
		},
		entity.PhaseWritten:      {{Type: entity.ActionWriteAnswer, Text: "x"}},
		entity.PhaseWrittenJudge: {{Type: entity.ActionJudgeWritten, Seat: seat, Correct: rng.IntN(2) == 0}},
		entity.PhaseAnswer:       {{Type: entity.ActionNext}},
		entity.PhaseFinalRemove:  {{Type: entity.ActionRemoveTheme, Theme: rng.IntN(3)}},
		entity.PhaseFinalStake:   {{Type: entity.ActionStake, Amount: 1}},
		entity.PhaseGameOver:     {{Type: entity.ActionRestart}},
		entity.PhaseLobby:        {{Type: entity.ActionStart}},
	}
	list := byPhase[g.phase()]
	return list[rng.IntN(len(list))]
}
