package game

import (
	"strings"
	"testing"
	"time"

	"svoyak/siq"
)

// ---- harness ----

// game is a room with a showman and players, driven only by actions: every
// timer is an hour long, so nothing fires on its own during a test.
type game struct {
	t       *testing.T
	r       *Room
	host    *Client
	players []*Client // index == seat
}

func question(price int, kind string, params ...siq.Param) siq.Question {
	return siq.Question{
		Price:  price,
		Type:   kind,
		Params: append([]siq.Param{{Name: "question", Items: []siq.Item{{Value: "Вопрос?"}}}}, params...),
		Right:  []string{"Ответ"},
	}
}

func numberSet(minimum, maximum, step int) siq.Param {
	return siq.Param{Name: "price", Type: "numberSet", NumberSet: &siq.NumberSet{Minimum: minimum, Maximum: maximum, Step: step}}
}

// newGame starts a game with one standard round holding qs in one theme and,
// if finalThemes > 0, a final round with that many themes.
func newGame(t *testing.T, players int, qs []siq.Question, finalThemes int) *game {
	t.Helper()
	pkg := &siq.Package{Name: "test", Rounds: []siq.Round{
		{Name: "Первый", Themes: []siq.Theme{{Name: "Тема", Questions: qs}}},
	}}
	if finalThemes > 0 {
		fin := siq.Round{Name: "Финал", Type: siq.RoundFinal}
		for i := range finalThemes {
			fin.Themes = append(fin.Themes, siq.Theme{
				Name:      "Финал " + string(rune('А'+i)),
				Questions: []siq.Question{question(0, "")},
			})
		}
		pkg.Rounds = append(pkg.Rounds, fin)
	}

	cfg := DefaultConfig()
	for _, d := range []*time.Duration{&cfg.IntroTime, &cfg.ButtonTime, &cfg.AnswerTime, &cfg.AnswerShowTime,
		&cfg.WrittenTime, &cfg.FinalStakeTime, &cfg.FinalTime} {
		*d = time.Hour
	}
	r := NewRoom("test", "", &Pack{ID: "test", Archive: &siq.Archive{Package: pkg}}, players, cfg)
	t.Cleanup(r.Close)

	g := &game{t: t, r: r}
	var err error
	if g.host, err = r.Join("Ведущий", RoleShowman, ""); err != nil {
		t.Fatal(err)
	}
	for i := range players {
		c, err := r.Join("Игрок"+string(rune('1'+i)), RolePlayer, "")
		if err != nil {
			t.Fatal(err)
		}
		if seat := g.seat(c); seat != i {
			t.Fatalf("player %d got seat %d", i, seat)
		}
		g.players = append(g.players, c)
	}
	g.ok(g.host, Action{Type: "start"})
	g.ok(g.host, Action{Type: "next"}) // round intro → choose
	g.wantPhase(PhaseChoose)
	g.setChooser(0)
	return g
}

func (g *game) seat(c *Client) int {
	g.r.mu.Lock()
	defer g.r.mu.Unlock()
	return g.r.seatOf(c)
}

// with runs fn under the room lock to read or arrange internal state.
func (g *game) with(fn func(r *Room)) {
	g.r.mu.Lock()
	defer g.r.mu.Unlock()
	fn(g.r)
}

func (g *game) setChooser(seat int) { g.with(func(r *Room) { r.chooser = seat }) }

func (g *game) ok(c *Client, a Action) {
	g.t.Helper()
	if err := g.r.Do(c, a); err != nil {
		g.t.Fatalf("%s %+v: unexpected error: %v", c.Name, a, err)
	}
}

func (g *game) fails(c *Client, a Action, wantErr string) {
	g.t.Helper()
	err := g.r.Do(c, a)
	if err == nil {
		g.t.Fatalf("%s %+v: want error %q, got nil", c.Name, a, wantErr)
	}
	if !strings.Contains(err.Error(), wantErr) {
		g.t.Fatalf("%s %+v: error %q does not contain %q", c.Name, a, err, wantErr)
	}
}

func (g *game) phase() Phase {
	var p Phase
	g.with(func(r *Room) { p = r.phase })
	return p
}

func (g *game) wantPhase(want Phase) {
	g.t.Helper()
	if got := g.phase(); got != want {
		g.t.Fatalf("phase = %q, want %q", got, want)
	}
}

func (g *game) scores() []int {
	var out []int
	g.with(func(r *Room) {
		for _, s := range r.seats {
			out = append(out, s.score)
		}
	})
	return out
}

func (g *game) wantScores(want ...int) {
	g.t.Helper()
	got := g.scores()
	for i := range want {
		if got[i] != want[i] {
			g.t.Fatalf("scores = %v, want %v", got, want)
		}
	}
}

func (g *game) setScores(scores ...int) {
	for i, s := range scores {
		g.ok(g.host, Action{Type: "setScore", Seat: i, Amount: s})
	}
}

func (g *game) answerer() int {
	a := -2
	g.with(func(r *Room) { a = r.cur.answerer })
	return a
}

func (g *game) price() int {
	p := -1
	g.with(func(r *Room) { p = r.cur.price })
	return p
}

// pick picks question qi of the only theme as the showman.
func (g *game) pick(qi int) { g.ok(g.host, Action{Type: "pick", Theme: 0, Question: qi}) }

// ---- button ----

func TestButton(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(100, ""), question(200, "")}, 0)
	p := g.players
	g.setChooser(2) // so that "the right answerer chooses next" is observable
	g.pick(0)
	g.wantPhase(PhaseQuestion)

	// False start: buzzing while the question is being read blocks the button for FalseStart.
	before := time.Now()
	g.fails(p[0], Action{Type: "buzz"}, "Фальстарт")
	g.with(func(r *Room) {
		blocked := r.seats[0].blockedUntil.Sub(before)
		if blocked < time.Second || blocked > 2*time.Second {
			t.Errorf("false start blocks for %v, want ~1s", blocked)
		}
	})
	g.ok(p[0], Action{Type: "buzz"}) // still blocked: silently ignored
	if a := g.answerer(); a != -1 {
		t.Fatalf("answerer = %d during reading, want none", a)
	}

	// Only the showman opens the buttons early.
	g.fails(p[1], Action{Type: "openButtons"}, "только ведущий")
	g.ok(g.host, Action{Type: "openButtons"})

	// A blocked player cannot buzz; the first unblocked one to buzz answers.
	g.ok(p[0], Action{Type: "buzz"})
	g.ok(p[1], Action{Type: "buzz"})
	g.ok(p[2], Action{Type: "buzz"}) // too late: ignored
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d, want 1 (first unblocked to buzz)", a)
	}

	// Wrong answer: minus price, buttons reopen for the others.
	g.fails(p[1], Action{Type: "judge", Correct: true}, "только ведущий")
	g.ok(g.host, Action{Type: "judge", Correct: false})
	g.wantScores(0, -100, 0)
	g.wantPhase(PhaseQuestion)
	g.fails(p[1], Action{Type: "buzz"}, "уже отвечали")

	// The block expires; the player who false-started may buzz now.
	g.with(func(r *Room) { r.seats[0].blockedUntil = time.Now().Add(-time.Millisecond) })
	g.ok(p[0], Action{Type: "buzz"})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}

	// Right answer: plus price, the answerer chooses next.
	g.ok(g.host, Action{Type: "judge", Correct: true})
	g.wantScores(100, -100, 0)
	g.wantPhase(PhaseAnswer)
	g.ok(g.host, Action{Type: "next"})
	g.wantPhase(PhaseChoose)
	g.with(func(r *Room) {
		if r.chooser != 0 {
			t.Errorf("chooser = %d, want 0 (last right answer)", r.chooser)
		}
	})
	g.fails(p[1], Action{Type: "pick", Theme: 0, Question: 1}, "не ваш ход")
	g.fails(p[0], Action{Type: "pick", Theme: 0, Question: 0}, "уже сыгран")
}

func TestButtonNobodyLeft(t *testing.T) {
	g := newGame(t, 2, []siq.Question{question(100, ""), question(200, "")}, 0)
	g.pick(0)
	g.ok(g.host, Action{Type: "openButtons"})
	for _, seat := range []int{0, 1} {
		g.ok(g.players[seat], Action{Type: "buzz"})
		g.ok(g.host, Action{Type: "judge", Correct: false})
	}
	// Everyone tried and failed: the answer is shown.
	g.wantScores(-100, -100)
	g.wantPhase(PhaseAnswer)
}

// ---- secret ----

func TestSecret(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(300, siq.QSecret), question(100, "")}, 0)
	p := g.players
	g.pick(0)
	g.wantPhase(PhaseSecretTransfer)

	g.with(func(r *Room) {
		if got := r.sec.candidates; len(got) != 2 || contains(got, 0) {
			t.Errorf("candidates = %v, want both players except the chooser", got)
		}
	})
	g.fails(p[1], Action{Type: "transfer", Seat: 2}, "не ваш ход")
	g.fails(p[0], Action{Type: "transfer", Seat: 0}, "передать нельзя")
	g.ok(p[0], Action{Type: "transfer", Seat: 2})

	// No numberSet: the question's own price, and only the recipient answers.
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 300 {
		t.Fatalf("price = %d, want 300", pr)
	}
	g.ok(g.host, Action{Type: "next"}) // reading done → recipient answers at once
	if a := g.answerer(); a != 2 {
		t.Fatalf("answerer = %d, want recipient 2", a)
	}
	g.ok(p[1], Action{Type: "buzz"}) // others' buzz is ignored
	if a := g.answerer(); a != 2 {
		t.Fatalf("answerer = %d after another buzz, want 2", a)
	}
	g.ok(g.host, Action{Type: "judge", Correct: false})
	g.wantScores(0, 0, -300)
	g.wantPhase(PhaseAnswer) // a fixed answerer gets one try
}

func TestSecretSelectionModeAny(t *testing.T) {
	q := question(300, siq.QSecret, siq.Param{Name: "selectionMode", Value: "any"})
	g := newGame(t, 3, []siq.Question{q, question(100, "")}, 0)
	g.pick(0)
	g.with(func(r *Room) {
		if !contains(r.sec.candidates, 0) {
			t.Errorf("candidates = %v, want the chooser included", r.sec.candidates)
		}
	})
	g.ok(g.players[0], Action{Type: "transfer", Seat: 0})
	g.wantPhase(PhaseQuestion)
}

func TestSecretPublicPrice(t *testing.T) {
	q := question(300, siq.QSecretPublicPrice, numberSet(100, 300, 100))
	g := newGame(t, 3, []siq.Question{q, question(100, "")}, 0)
	p := g.players
	g.pick(0)
	g.ok(p[0], Action{Type: "transfer", Seat: 1})
	g.wantPhase(PhaseSecretPrice)
	g.with(func(r *Room) {
		if got := r.sec.options; len(got) != 3 || got[0] != 100 || got[2] != 300 {
			t.Errorf("options = %v, want [100 200 300]", got)
		}
	})
	g.fails(p[2], Action{Type: "secretPrice", Amount: 200}, "не ваш ход")
	g.fails(p[1], Action{Type: "secretPrice", Amount: 250}, "предложенных цен")
	g.ok(p[1], Action{Type: "secretPrice", Amount: 200})
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 200 {
		t.Fatalf("price = %d, want 200", pr)
	}
	g.ok(g.host, Action{Type: "next"})
	g.ok(g.host, Action{Type: "judge", Correct: true})
	g.wantScores(0, 200, 0)
}

func TestSecretFixedNumberSet(t *testing.T) {
	q := question(300, siq.QSecret, numberSet(700, 700, 0))
	g := newGame(t, 2, []siq.Question{q, question(100, "")}, 0)
	g.pick(0) // two players: the only candidate gets it automatically
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 700 {
		t.Fatalf("price = %d, want 700 (min == max)", pr)
	}
}

func TestSecretNoQuestion(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(400, siq.QSecretNoQuestion), question(100, "")}, 0)
	g.pick(0)
	g.ok(g.players[0], Action{Type: "transfer", Seat: 2})
	// The recipient just gets the price; the answer is shown.
	g.wantScores(0, 0, 400)
	g.wantPhase(PhaseAnswer)
}

// ---- auction ----

func TestAuctionRaiseAndAllIn(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(200, siq.QStake), question(100, "")}, 0)
	p := g.players
	g.setScores(1000, 500, 300)
	g.pick(0)
	g.wantPhase(PhaseAuction)

	g.fails(p[0], Action{Type: "bid", Kind: "pass"}, "Первую ставку пропустить нельзя")
	g.fails(p[1], Action{Type: "bid", Kind: "raise", Amount: 300}, "не ваш ход")
	g.ok(p[0], Action{Type: "bid", Kind: "raise", Amount: 200}) // nominal
	g.fails(p[1], Action{Type: "bid", Kind: "raise", Amount: 250}, "не меньше 300")
	g.fails(p[1], Action{Type: "bid", Kind: "raise", Amount: 600}, "больше вашего счёта")
	g.ok(p[1], Action{Type: "bid", Kind: "raise", Amount: 300})

	// Seat 2 has 300 and cannot outbid 300: skipped, the turn is back at seat 0.
	g.with(func(r *Room) {
		if r.auc.turn != 0 {
			t.Fatalf("turn = %d, want 0 (seat 2 cannot outbid)", r.auc.turn)
		}
	})
	g.ok(p[0], Action{Type: "bid", Kind: "allin"})

	// Nobody can outbid 1000: seat 0 wins and answers for 1000.
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 1000 {
		t.Fatalf("price = %d, want 1000", pr)
	}
	g.ok(g.host, Action{Type: "next"})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want auction winner 0", a)
	}
	g.ok(g.host, Action{Type: "judge", Correct: true})
	g.wantScores(2000, 500, 300)
}

func TestAuctionAllInOverAllIn(t *testing.T) {
	g := newGame(t, 2, []siq.Question{question(200, siq.QStakeAll), question(100, "")}, 0)
	p := g.players
	g.setScores(500, 1000)
	g.pick(0)
	g.wantPhase(PhaseAuction)
	g.ok(p[0], Action{Type: "bid", Kind: "allin"})
	g.fails(p[1], Action{Type: "bid", Kind: "raise", Amount: 900}, "После ва-банка")
	g.ok(p[1], Action{Type: "bid", Kind: "allin"})
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 1000 {
		t.Fatalf("price = %d, want 1000", pr)
	}
	g.ok(g.host, Action{Type: "next"})
	g.ok(g.host, Action{Type: "judge", Correct: false})
	g.wantScores(500, 0)
}

func TestAuctionAllPass(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(200, siq.QStake), question(100, "")}, 0)
	p := g.players
	g.setScores(1000, 1000, 1000)
	g.pick(0)
	g.ok(p[0], Action{Type: "bid", Kind: "raise", Amount: 200})
	g.ok(p[1], Action{Type: "bid", Kind: "pass"})
	g.ok(p[2], Action{Type: "bid", Kind: "pass"})
	// Everyone else passed: the nominal bid wins.
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 200 {
		t.Fatalf("price = %d, want 200", pr)
	}
	g.ok(g.host, Action{Type: "next"})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}
}

func TestAuctionAllInNeedsNominal(t *testing.T) {
	g := newGame(t, 2, []siq.Question{question(500, siq.QStake), question(100, "")}, 0)
	g.setScores(300, 1000)
	g.pick(0)
	g.fails(g.players[0], Action{Type: "bid", Kind: "allin"}, "меньше номинала")
}

// ---- no risk, for all, for yourself ----

func TestNoRisk(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(200, siq.QNoRisk), question(100, siq.QNoRisk)}, 0)
	g.pick(0)
	g.wantPhase(PhaseQuestion)
	if pr := g.price(); pr != 400 {
		t.Fatalf("price = %d, want doubled 400", pr)
	}
	g.ok(g.host, Action{Type: "next"})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want the chooser", a)
	}
	g.ok(g.host, Action{Type: "judge", Correct: false})
	g.wantScores(0, 0, 0) // no penalty
	g.wantPhase(PhaseAnswer)

	g.ok(g.host, Action{Type: "next"})
	g.setChooser(1)
	g.pick(1)
	g.ok(g.host, Action{Type: "next"})
	g.ok(g.host, Action{Type: "judge", Correct: true})
	g.wantScores(0, 200, 0)
}

func TestForAll(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(300, siq.QForAll), question(100, "")}, 0)
	p := g.players
	g.pick(0)
	g.wantPhase(PhaseWritten)
	g.fails(g.host, Action{Type: "writeAnswer", Text: "x"}, "недоступно")
	g.ok(p[0], Action{Type: "writeAnswer", Text: "Ответ"})
	g.ok(p[1], Action{Type: "writeAnswer", Text: "нет"})
	g.wantPhase(PhaseWritten)
	g.ok(p[2], Action{Type: "writeAnswer", Text: "Ответ"})
	g.wantPhase(PhaseWrittenJudge) // everyone answered

	g.fails(p[0], Action{Type: "judgeWritten", Seat: 0, Correct: true}, "только ведущий")
	g.ok(g.host, Action{Type: "judgeWritten", Seat: 0, Correct: true})
	g.ok(g.host, Action{Type: "judgeWritten", Seat: 1, Correct: false})
	g.wantScores(0, 0, 0) // scores change only after every verdict
	g.ok(g.host, Action{Type: "judgeWritten", Seat: 2, Correct: true})
	g.wantScores(300, -300, 300)
	g.wantPhase(PhaseAnswer)
}

func TestForYourself(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(200, siq.QForYourself), question(100, "")}, 0)
	g.setChooser(1)
	g.pick(0)
	g.ok(g.host, Action{Type: "openButtons"})
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d, want the chooser 1", a)
	}
	g.ok(g.players[0], Action{Type: "buzz"})
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d after another buzz, want 1", a)
	}
	g.ok(g.host, Action{Type: "judge", Correct: false})
	g.wantScores(0, -200, 0)
	g.wantPhase(PhaseAnswer)
}

// ---- final ----

func TestFinal(t *testing.T) {
	g := newGame(t, 3, []siq.Question{question(100, "")}, 3)
	p := g.players
	g.setScores(500, 300, 0)
	g.ok(g.host, Action{Type: "nextRound"})
	g.wantPhase(PhaseRoundIntro)
	g.ok(g.host, Action{Type: "next"})
	g.wantPhase(PhaseFinalRemove)

	// Only players with a positive score play; the lowest removes first.
	g.with(func(r *Room) {
		if got := r.fin.participants; len(got) != 2 || contains(got, 2) {
			t.Fatalf("participants = %v, want [0 1]", got)
		}
		if r.fin.turn != 1 {
			t.Fatalf("first to remove = %d, want 1 (lowest score)", r.fin.turn)
		}
	})
	g.fails(p[0], Action{Type: "removeTheme", Theme: 0}, "не ваш ход")
	g.ok(p[1], Action{Type: "removeTheme", Theme: 0})
	g.fails(p[0], Action{Type: "removeTheme", Theme: 0}, "убрать нельзя")
	g.ok(p[0], Action{Type: "removeTheme", Theme: 2})

	// One theme is left: stakes.
	g.wantPhase(PhaseFinalStake)
	g.with(func(r *Room) {
		if r.fin.theme != 1 {
			t.Fatalf("final theme = %d, want 1", r.fin.theme)
		}
	})
	g.fails(p[2], Action{Type: "stake", Amount: 1}, "недоступно")
	g.fails(p[0], Action{Type: "stake", Amount: 0}, "от 1 до вашего счёта")
	g.fails(p[0], Action{Type: "stake", Amount: 501}, "от 1 до вашего счёта")
	g.ok(p[0], Action{Type: "stake", Amount: 400})
	g.wantPhase(PhaseFinalStake)
	g.ok(p[1], Action{Type: "stake", Amount: 300})

	// All stakes are in: written answers.
	g.wantPhase(PhaseWritten)
	g.fails(p[2], Action{Type: "writeAnswer", Text: "x"}, "недоступно")
	g.ok(p[0], Action{Type: "writeAnswer", Text: "Ответ"})
	g.ok(p[1], Action{Type: "writeAnswer", Text: "нет"})
	g.wantPhase(PhaseWrittenJudge)
	g.ok(g.host, Action{Type: "judgeWritten", Seat: 0, Correct: true})
	g.ok(g.host, Action{Type: "judgeWritten", Seat: 1, Correct: false})
	g.wantScores(900, 0, 0)
	g.wantPhase(PhaseAnswer)
	g.ok(g.host, Action{Type: "next"})
	g.wantPhase(PhaseGameOver)
}

func TestFinalSkippedWithoutPositiveScores(t *testing.T) {
	g := newGame(t, 2, []siq.Question{question(100, "")}, 2)
	g.setScores(0, -100)
	g.ok(g.host, Action{Type: "nextRound"})
	g.ok(g.host, Action{Type: "next"})
	g.wantPhase(PhaseGameOver)
}

func TestFinalMissingStakesDefaultToOne(t *testing.T) {
	g := newGame(t, 2, []siq.Question{question(100, "")}, 1)
	g.setScores(500, 300)
	g.ok(g.host, Action{Type: "nextRound"})
	g.ok(g.host, Action{Type: "next"})
	g.wantPhase(PhaseFinalStake) // a single theme: nothing to remove
	g.ok(g.players[0], Action{Type: "stake", Amount: 200})
	g.ok(g.host, Action{Type: "next"}) // showman stops waiting for stakes
	g.wantPhase(PhaseWritten)
	g.with(func(r *Room) {
		if s := r.seats[1]; !s.stakeSet || s.stake != 1 {
			t.Errorf("missing stake = %d (set %v), want 1", s.stake, s.stakeSet)
		}
	})
}

// ---- showman ----

func TestSetScore(t *testing.T) {
	g := newGame(t, 2, []siq.Question{question(100, "")}, 0)
	g.ok(g.host, Action{Type: "setScore", Seat: 1, Amount: -250})
	g.wantScores(0, -250)
	g.fails(g.players[0], Action{Type: "setScore", Seat: 0, Amount: 1000}, "только ведущий")
	g.fails(g.host, Action{Type: "setScore", Seat: 5, Amount: 1}, "Нет такого игрока")
	g.fails(g.host, Action{Type: "setScore", Seat: -1, Amount: 1}, "Нет такого игрока")
	g.wantScores(0, -250)
}
