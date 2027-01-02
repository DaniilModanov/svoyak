package game

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/siq"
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

const (
	rightAnswer = "Ответ"
	finalName   = "Финал"
)

func question(price int, kind string, params ...entity.Param) entity.Question {
	return entity.Question{
		Price:  price,
		Type:   kind,
		Params: append([]entity.Param{{Name: "question", Items: []entity.Item{{Value: "Вопрос?"}}}}, params...),
		Right:  []string{rightAnswer},
	}
}

func numberSet(minimum, maximum, step int) entity.Param {
	return entity.Param{
		Name: "price", Type: "numberSet",
		NumberSet: &entity.NumberSet{Minimum: minimum, Maximum: maximum, Step: step},
	}
}

// frozenConfig has timers so long that nothing fires on its own during a test.
func frozenConfig() entity.Config {
	cfg := entity.DefaultConfig()
	for _, d := range []*time.Duration{
		&cfg.IntroTime, &cfg.ButtonTime, &cfg.AnswerTime, &cfg.AnswerShowTime,
		&cfg.WrittenTime, &cfg.FinalStakeTime, &cfg.FinalTime, &cfg.OfflineTimeout,
	} {
		*d = time.Hour
	}
	return cfg
}

// join adds a participant to the room.
func join(t *testing.T, r *Room, name string, role entity.Role) *Client {
	t.Helper()
	c, err := r.Join(name, role, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// newGame starts a game with one standard round holding qs in one theme and,
// if finalThemes > 0, a final round with that many themes.
func newGame(t *testing.T, players int, qs []entity.Question, finalThemes int) *game {
	t.Helper()
	pkg := &entity.Package{Name: "test", Rounds: []entity.Round{
		{Name: "Первый", Themes: []entity.Theme{{Name: "Тема", Questions: qs}}},
	}}
	if finalThemes > 0 {
		fin := entity.Round{Name: finalName, Type: entity.RoundFinal}
		for i := range finalThemes {
			fin.Themes = append(fin.Themes, entity.Theme{
				Name:      "Финал " + string(rune('А'+i)),
				Questions: []entity.Question{question(0, "")},
			})
		}
		pkg.Rounds = append(pkg.Rounds, fin)
	}

	r := NewRoom(pkg.Name, "", &Pack{ID: pkg.Name, Archive: &siq.Archive{Package: pkg}}, players, frozenConfig())
	t.Cleanup(r.Close)

	g := &game{t: t, r: r, host: join(t, r, "Ведущий", entity.RoleShowman)}
	for i := range players {
		c := join(t, r, "Игрок"+string(rune('1'+i)), entity.RolePlayer)
		if seat := g.seat(c); seat != i {
			t.Fatalf("player %d got seat %d", i, seat)
		}
		g.players = append(g.players, c)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionStart})
	g.ok(g.host, entity.Action{Type: entity.ActionNext}) // round intro → choose
	g.wantPhase(entity.PhaseChoose)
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

func (g *game) ok(c *Client, a entity.Action) {
	g.t.Helper()
	if err := g.r.Do(c, a); err != nil {
		g.t.Fatalf("%s %+v: unexpected error: %v", c.Name, a, err)
	}
	g.checkViews()
}

// checkViews проверяет, что клиенты получают массивы, а не null: клиент
// рисует такие поля без проверки и падает на null.
func (g *game) checkViews() {
	g.t.Helper()
	for _, c := range append([]*Client{g.host}, g.players...) {
		if fields := nilSlices("View", reflect.ValueOf(g.r.View(c))); len(fields) > 0 {
			g.t.Fatalf("%s: в JSON уйдёт null вместо массива: %v", c.Name, fields)
		}
	}
}

// nilSlices возвращает пути к nil-срезам, у которых в JSON нет omitempty.
func nilSlices(path string, v reflect.Value) []string {
	var out []string
	switch v.Kind() { //nolint:exhaustive // остальные виды не содержат срезов
	case reflect.Pointer:
		if !v.IsNil() {
			out = nilSlices(path, v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			out = append(out, nilSlices(fmt.Sprintf("%s[%d]", path, i), v.Index(i))...)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			field, value := v.Type().Field(i), v.Field(i)
			name := path + "." + field.Name
			if value.Kind() == reflect.Slice && value.IsNil() && !strings.Contains(field.Tag.Get("json"), "omitempty") {
				out = append(out, name)
			}
			out = append(out, nilSlices(name, value)...)
		}
	}
	return out
}

func (g *game) fails(c *Client, a entity.Action, wantErr string) {
	g.t.Helper()
	err := g.r.Do(c, a)
	if err == nil {
		g.t.Fatalf("%s %+v: want error %q, got nil", c.Name, a, wantErr)
	}
	if !strings.Contains(err.Error(), wantErr) {
		g.t.Fatalf("%s %+v: error %q does not contain %q", c.Name, a, err, wantErr)
	}
}

func (g *game) phase() entity.Phase {
	var p entity.Phase
	g.with(func(r *Room) { p = r.phase })
	return p
}

func (g *game) wantPhase(want entity.Phase) {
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
		g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: i, Amount: s})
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
func (g *game) pick(qi int) {
	g.ok(g.host, entity.Action{Type: entity.ActionPick, Theme: 0, Question: qi})
}

// ---- button ----

func TestButton(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(100, ""), question(200, "")}, 0)
	p := g.players
	g.setChooser(2) // so that "the right answerer chooses next" is observable
	g.pick(0)
	g.wantPhase(entity.PhaseQuestion)

	// False start: buzzing while the question is being read blocks the button for FalseStart.
	before := time.Now()
	g.fails(p[0], entity.Action{Type: entity.ActionBuzz}, "Фальстарт")
	g.with(func(r *Room) {
		blocked := r.seats[0].blockedUntil.Sub(before)
		if blocked < time.Second || blocked > 2*time.Second {
			t.Errorf("false start blocks for %v, want ~1s", blocked)
		}
	})
	g.ok(p[0], entity.Action{Type: entity.ActionBuzz}) // still blocked: silently ignored
	if a := g.answerer(); a != -1 {
		t.Fatalf("answerer = %d during reading, want none", a)
	}

	// Only the showman opens the buttons early.
	g.fails(p[1], entity.Action{Type: entity.ActionOpenButtons}, "только ведущий")
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})

	// A blocked player cannot buzz; the first unblocked one to buzz answers.
	g.ok(p[0], entity.Action{Type: entity.ActionBuzz})
	g.ok(p[1], entity.Action{Type: entity.ActionBuzz})
	g.ok(p[2], entity.Action{Type: entity.ActionBuzz}) // too late: ignored
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d, want 1 (first unblocked to buzz)", a)
	}

	// Wrong answer: minus price, buttons reopen for the others.
	g.fails(p[1], entity.Action{Type: entity.ActionJudge, Correct: true}, "только ведущий")
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})
	g.wantScores(0, -100, 0)
	g.wantPhase(entity.PhaseQuestion)
	g.fails(p[1], entity.Action{Type: entity.ActionBuzz}, "уже отвечали")

	// The block expires; the player who false-started may buzz now.
	g.with(func(r *Room) { r.seats[0].blockedUntil = time.Now().Add(-time.Millisecond) })
	g.ok(p[0], entity.Action{Type: entity.ActionBuzz})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}

	// Right answer: plus price, the answerer chooses next.
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
	g.wantScores(100, -100, 0)
	g.wantPhase(entity.PhaseAnswer)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseChoose)
	g.with(func(r *Room) {
		if r.chooser != 0 {
			t.Errorf("chooser = %d, want 0 (last right answer)", r.chooser)
		}
	})
	g.fails(p[1], entity.Action{Type: entity.ActionPick, Theme: 0, Question: 1}, "не ваш ход")
	g.fails(p[0], entity.Action{Type: entity.ActionPick, Theme: 0, Question: 0}, "уже сыгран")
}

func TestButtonNobodyLeft(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(100, ""), question(200, "")}, 0)
	g.pick(0)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	for _, seat := range []int{0, 1} {
		g.ok(g.players[seat], entity.Action{Type: entity.ActionBuzz})
		g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})
	}
	// Everyone tried and failed: the answer is shown.
	g.wantScores(-100, -100)
	g.wantPhase(entity.PhaseAnswer)
}

// ---- secret ----

func TestSecret(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(300, entity.QSecret), question(100, "")}, 0)
	p := g.players
	g.pick(0)
	g.wantPhase(entity.PhaseSecretTransfer)

	g.with(func(r *Room) {
		if got := r.sec.candidates; len(got) != 2 || slices.Contains(got, 0) {
			t.Errorf("candidates = %v, want both players except the chooser", got)
		}
	})
	g.fails(p[1], entity.Action{Type: entity.ActionTransfer, Seat: 2}, "не ваш ход")
	g.fails(p[0], entity.Action{Type: entity.ActionTransfer, Seat: 0}, "передать нельзя")
	g.ok(p[0], entity.Action{Type: entity.ActionTransfer, Seat: 2})

	// No numberSet: the question's own price, and only the recipient answers.
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 300 {
		t.Fatalf("price = %d, want 300", pr)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext}) // reading done → recipient answers at once
	if a := g.answerer(); a != 2 {
		t.Fatalf("answerer = %d, want recipient 2", a)
	}
	g.ok(p[1], entity.Action{Type: entity.ActionBuzz}) // others' buzz is ignored
	if a := g.answerer(); a != 2 {
		t.Fatalf("answerer = %d after another buzz, want 2", a)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})
	g.wantScores(0, 0, -300)
	g.wantPhase(entity.PhaseAnswer) // a fixed answerer gets one try
}

func TestSecretSelectionModeAny(t *testing.T) {
	t.Parallel()
	q := question(300, entity.QSecret, entity.Param{Name: "selectionMode", Value: "any"})
	g := newGame(t, 3, []entity.Question{q, question(100, "")}, 0)
	g.pick(0)
	g.with(func(r *Room) {
		if !slices.Contains(r.sec.candidates, 0) {
			t.Errorf("candidates = %v, want the chooser included", r.sec.candidates)
		}
	})
	g.ok(g.players[0], entity.Action{Type: entity.ActionTransfer, Seat: 0})
	g.wantPhase(entity.PhaseQuestion)
}

func TestSecretPublicPrice(t *testing.T) {
	t.Parallel()
	q := question(300, entity.QSecretPublicPrice, numberSet(100, 300, 100))
	g := newGame(t, 3, []entity.Question{q, question(100, "")}, 0)
	p := g.players
	g.pick(0)
	g.ok(p[0], entity.Action{Type: entity.ActionTransfer, Seat: 1})
	g.wantPhase(entity.PhaseSecretPrice)
	g.with(func(r *Room) {
		if got := r.sec.options; len(got) != 3 || got[0] != 100 || got[2] != 300 {
			t.Errorf("options = %v, want [100 200 300]", got)
		}
	})
	g.fails(p[2], entity.Action{Type: entity.ActionSecretPrice, Amount: 200}, "не ваш ход")
	g.fails(p[1], entity.Action{Type: entity.ActionSecretPrice, Amount: 250}, "предложенных цен")
	g.ok(p[1], entity.Action{Type: entity.ActionSecretPrice, Amount: 200})
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 200 {
		t.Fatalf("price = %d, want 200", pr)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
	g.wantScores(0, 200, 0)
}

func TestSecretFixedNumberSet(t *testing.T) {
	t.Parallel()
	q := question(300, entity.QSecret, numberSet(700, 700, 0))
	g := newGame(t, 2, []entity.Question{q, question(100, "")}, 0)
	g.pick(0) // two players: the only candidate gets it automatically
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 700 {
		t.Fatalf("price = %d, want 700 (min == max)", pr)
	}
}

func TestSecretNoQuestion(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(400, entity.QSecretNoQuestion), question(100, "")}, 0)
	g.pick(0)
	g.ok(g.players[0], entity.Action{Type: entity.ActionTransfer, Seat: 2})
	// The recipient just gets the price; the answer is shown.
	g.wantScores(0, 0, 400)
	g.wantPhase(entity.PhaseAnswer)
}

// ---- auction ----

func TestAuctionRaiseAndAllIn(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(200, entity.QStake), question(100, "")}, 0)
	p := g.players
	g.setScores(1000, 500, 300)
	g.pick(0)
	g.wantPhase(entity.PhaseAuction)

	g.fails(p[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidPass}, "Первую ставку пропустить нельзя")
	g.fails(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 300}, "не ваш ход")
	g.ok(p[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 200}) // nominal
	g.fails(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 250}, "не меньше 300")
	g.fails(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 600}, "больше вашего счёта")
	g.ok(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 300})

	// Seat 2 has 300 and cannot outbid 300: skipped, the turn is back at seat 0.
	g.with(func(r *Room) {
		if r.auc.turn != 0 {
			t.Fatalf("turn = %d, want 0 (seat 2 cannot outbid)", r.auc.turn)
		}
	})
	g.ok(p[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidAllIn})

	// Nobody can outbid 1000: seat 0 wins and answers for 1000.
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 1000 {
		t.Fatalf("price = %d, want 1000", pr)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want auction winner 0", a)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
	g.wantScores(2000, 500, 300)
}

func TestAuctionAllInOverAllIn(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(200, entity.QStakeAll), question(100, "")}, 0)
	p := g.players
	g.setScores(500, 1000)
	g.pick(0)
	g.wantPhase(entity.PhaseAuction)
	g.ok(p[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidAllIn})
	g.fails(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 900}, "После ва-банка")
	g.ok(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidAllIn})
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 1000 {
		t.Fatalf("price = %d, want 1000", pr)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})
	g.wantScores(500, 0)
}

func TestAuctionAllPass(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(200, entity.QStake), question(100, "")}, 0)
	p := g.players
	g.setScores(1000, 1000, 1000)
	g.pick(0)
	g.ok(p[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 200})
	g.ok(p[1], entity.Action{Type: entity.ActionBid, Kind: entity.BidPass})
	g.ok(p[2], entity.Action{Type: entity.ActionBid, Kind: entity.BidPass})
	// Everyone else passed: the nominal bid wins.
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 200 {
		t.Fatalf("price = %d, want 200", pr)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want 0", a)
	}
}

func TestAuctionAllInNeedsNominal(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(500, entity.QStake), question(100, "")}, 0)
	g.setScores(300, 1000)
	g.pick(0)
	g.fails(g.players[0], entity.Action{Type: entity.ActionBid, Kind: entity.BidAllIn}, "меньше номинала")
}

// ---- no risk, for all, for yourself ----

func TestNoRisk(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(200, entity.QNoRisk), question(100, entity.QNoRisk)}, 0)
	g.pick(0)
	g.wantPhase(entity.PhaseQuestion)
	if pr := g.price(); pr != 400 {
		t.Fatalf("price = %d, want doubled 400", pr)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	if a := g.answerer(); a != 0 {
		t.Fatalf("answerer = %d, want the chooser", a)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})
	g.wantScores(0, 0, 0) // no penalty
	g.wantPhase(entity.PhaseAnswer)

	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.setChooser(1)
	g.pick(1)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: true})
	g.wantScores(0, 200, 0)
}

func TestForAll(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(300, entity.QForAll), question(100, "")}, 0)
	p := g.players
	g.pick(0)
	g.wantPhase(entity.PhaseWritten)
	g.fails(g.host, entity.Action{Type: entity.ActionWriteAnswer, Text: "x"}, "недоступно")
	g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
	g.ok(p[1], entity.Action{Type: entity.ActionWriteAnswer, Text: "нет"})
	g.wantPhase(entity.PhaseWritten)
	g.ok(p[2], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
	g.wantPhase(entity.PhaseWrittenJudge) // everyone answered

	g.fails(p[0], entity.Action{Type: entity.ActionJudgeWritten, Seat: 0, Correct: true}, "только ведущий")
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 0, Correct: true})
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 1, Correct: false})
	g.wantScores(0, 0, 0) // scores change only after every verdict
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 2, Correct: true})
	g.wantScores(300, -300, 300)
	g.wantPhase(entity.PhaseAnswer)
}

func TestForYourself(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(200, entity.QForYourself), question(100, "")}, 0)
	g.setChooser(1)
	g.pick(0)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d, want the chooser 1", a)
	}
	g.ok(g.players[0], entity.Action{Type: entity.ActionBuzz})
	if a := g.answerer(); a != 1 {
		t.Fatalf("answerer = %d after another buzz, want 1", a)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: false})
	g.wantScores(0, -200, 0)
	g.wantPhase(entity.PhaseAnswer)
}

// ---- final ----

func TestFinal(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(100, "")}, 3)
	p := g.players
	g.setScores(500, 300, 0)
	g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
	g.wantPhase(entity.PhaseRoundIntro)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseFinalRemove)

	// Only players with a positive score play; the lowest removes first.
	g.with(func(r *Room) {
		if got := r.fin.participants; len(got) != 2 || slices.Contains(got, 2) {
			t.Fatalf("participants = %v, want [0 1]", got)
		}
		if r.fin.turn != 1 {
			t.Fatalf("first to remove = %d, want 1 (lowest score)", r.fin.turn)
		}
	})
	g.fails(p[0], entity.Action{Type: entity.ActionRemoveTheme, Theme: 0}, "не ваш ход")
	g.ok(p[1], entity.Action{Type: entity.ActionRemoveTheme, Theme: 0})
	g.fails(p[0], entity.Action{Type: entity.ActionRemoveTheme, Theme: 0}, "убрать нельзя")
	g.ok(p[0], entity.Action{Type: entity.ActionRemoveTheme, Theme: 2})

	// One theme is left: stakes.
	g.wantPhase(entity.PhaseFinalStake)
	g.with(func(r *Room) {
		if r.fin.theme != 1 {
			t.Fatalf("final theme = %d, want 1", r.fin.theme)
		}
	})
	g.fails(p[2], entity.Action{Type: entity.ActionStake, Amount: 1}, "недоступно")
	g.fails(p[0], entity.Action{Type: entity.ActionStake, Amount: 0}, "от 1 до вашего счёта")
	g.fails(p[0], entity.Action{Type: entity.ActionStake, Amount: 501}, "от 1 до вашего счёта")
	g.ok(p[0], entity.Action{Type: entity.ActionStake, Amount: 400})
	g.wantPhase(entity.PhaseFinalStake)
	g.ok(p[1], entity.Action{Type: entity.ActionStake, Amount: 300})

	// All stakes are in: written answers.
	g.wantPhase(entity.PhaseWritten)
	g.fails(p[2], entity.Action{Type: entity.ActionWriteAnswer, Text: "x"}, "недоступно")
	g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: rightAnswer})
	g.ok(p[1], entity.Action{Type: entity.ActionWriteAnswer, Text: "нет"})
	g.wantPhase(entity.PhaseWrittenJudge)
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 0, Correct: true})
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: 1, Correct: false})
	g.wantScores(900, 0, 0)
	g.wantPhase(entity.PhaseAnswer)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseGameOver)
}

func TestFinalSkippedWithoutPositiveScores(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(100, "")}, 2)
	g.setScores(0, -100)
	g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseGameOver)
}

func TestFinalMissingStakesDefaultToOne(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(100, "")}, 1)
	g.setScores(500, 300)
	g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantPhase(entity.PhaseFinalStake) // a single theme: nothing to remove
	g.ok(g.players[0], entity.Action{Type: entity.ActionStake, Amount: 200})
	g.ok(g.host, entity.Action{Type: entity.ActionNext}) // showman stops waiting for stakes
	g.wantPhase(entity.PhaseWritten)
	g.with(func(r *Room) {
		if s := r.seats[1]; !s.stakeSet || s.stake != 1 {
			t.Errorf("missing stake = %d (set %v), want 1", s.stake, s.stakeSet)
		}
	})
}

// ---- view ----

// Комната без игроков и зрителей: все списки пустые, но не null.
func TestViewEmptyRoom(t *testing.T) {
	t.Parallel()
	r := testRoom()
	t.Cleanup(r.Close)
	g := &game{t: t, r: r, host: join(t, r, "Ведущий", entity.RoleShowman)}
	g.checkViews()
}

// ---- showman ----

func TestSetScore(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(100, "")}, 0)
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 1, Amount: -250})
	g.wantScores(0, -250)
	g.fails(g.players[0], entity.Action{Type: entity.ActionSetScore, Seat: 0, Amount: 1000}, "только ведущий")
	g.fails(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 5, Amount: 1}, "Нет такого игрока")
	g.fails(g.host, entity.Action{Type: entity.ActionSetScore, Seat: -1, Amount: 1}, "Нет такого игрока")
	g.wantScores(0, -250)
}
