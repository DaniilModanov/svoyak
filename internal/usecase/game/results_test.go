package game

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	"svoyak/internal/entity"
)

// ---- helpers ----

// Names newGame gives.
const (
	player1 = "Игрок1"
	player2 = "Игрок2"
	player3 = "Игрок3"
)

// firstAnswers plays question qi: the first player buzzes and is judged.
func (g *game) firstAnswers(qi, verdict int) {
	g.t.Helper()
	g.pick(qi)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	g.judgeOral(0, verdict == verdictRight)
	if verdict == verdictWrong {
		g.ok(g.host, entity.Action{Type: entity.ActionSkip})
	}
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
}

func (g *game) judgeOral(seat int, right bool) {
	g.t.Helper()
	g.ok(g.players[seat], entity.Action{Type: entity.ActionBuzz})
	g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: right})
}

func (g *game) judgeWritten(seat int, right bool) {
	g.t.Helper()
	g.ok(g.host, entity.Action{Type: entity.ActionJudgeWritten, Seat: seat, Correct: right})
}

func (g *game) end() {
	g.t.Helper()
	for range 5 {
		if g.phase() == entity.PhaseGameOver {
			return
		}
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
	}
	g.wantPhase(entity.PhaseGameOver)
}

// wantResults ends the game and compares the results the showman sees.
func (g *game) wantResults(want ...ResultView) {
	g.t.Helper()
	g.end()
	got := g.r.View(g.host).Results
	if len(got) != len(want) {
		g.t.Fatalf("%d results, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			g.t.Errorf("result %d = %s, want %s", i, describe(got[i]), describe(want[i]))
		}
	}
}

func describe(v ResultView) string {
	return fmt.Sprintf("%+v, best round %+v, best question %+v", v, v.BestRound, v.BestQuestion)
}

func inFirst(points int) *BestRoundView { return &BestRoundView{Name: "Первый", Points: points} }

func inTheme(price int) *BestQuestionView { return &BestQuestionView{Theme: "Тема", Price: price} }

func (g *game) lastFeed() string {
	feed := g.r.View(g.host).Feed
	return feed[len(feed)-1].Text
}

// checkRecords: every player at the table has a record with the same score,
// and the score is what the rounds and the showman's edits add up to.
func checkRecords(t *testing.T, when string) func(r *Room) {
	t.Helper()
	return func(r *Room) {
		for _, rec := range r.records {
			sum := rec.edits
			for _, points := range rec.rounds {
				sum += points
			}
			if sum != rec.score {
				t.Fatalf("%s: %s has %d points, but the parts give %d", when, rec.client.Name, rec.score, sum)
			}
		}
		if r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) {
			return
		}
		for _, i := range r.activeSeats() {
			rec := r.recordOf(r.seats[i].clientID)
			if rec == nil || rec.score != r.seats[i].score {
				t.Fatalf("%s: seat %d has score %d, record %+v", when, i, r.seats[i].score, rec)
			}
		}
	}
}

// ---- counting ----

func TestResultsCountAnswers(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, []entity.Question{question(100, ""), question(300, ""), question(200, "")}, 0)
	if res := g.r.View(g.host).Results; res != nil {
		t.Fatalf("results before the end: %+v", res)
	}
	// Two wrong answers and a right one to the same question.
	g.pick(0)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	g.judgeOral(1, false)
	g.judgeOral(2, false)
	g.judgeOral(0, true)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.firstAnswers(1, verdictRight)
	g.firstAnswers(2, verdictRight)

	// A negative score has a place like any other; no gain — no best round.
	g.wantResults(
		ResultView{Place: 1, Name: player1, Score: 600, Right: 3, BestRound: inFirst(600), BestQuestion: inTheme(300)},
		ResultView{Place: 2, Name: player2, Score: -100, Wrong: 1},
		ResultView{Place: 2, Name: player3, Score: -100, Wrong: 1},
	)
	if last := g.lastFeed(); !strings.Contains(last, "Победитель — Игрок1 (600)") {
		t.Errorf("feed ends with %q", last)
	}
}

func TestResultsTies(t *testing.T) {
	t.Parallel()
	g := newGame(t, 4, plain(1), 0)
	g.setScores(100, 500, 500, -200)
	g.end()
	res := g.r.View(g.host).Results
	got, names := make([]int, 0, len(res)), make([]string, 0, len(res))
	for _, v := range res {
		got = append(got, v.Place)
		names = append(names, v.Name)
	}
	if want := []int{1, 1, 3, 4}; !reflect.DeepEqual(got, want) {
		t.Errorf("places = %v, want %v", got, want)
	}
	if want := []string{player2, player3, player1, "Игрок4"}; !reflect.DeepEqual(names, want) {
		t.Errorf("order = %v, want %v", names, want)
	}
	if last := g.lastFeed(); !strings.Contains(last, "Победители — Игрок2, Игрок3 (500)") {
		t.Errorf("feed ends with %q", last)
	}
}

// What a question cost is what the player played for, not the price on the board.
func TestResultsPriceIsWhatWasAtStake(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		kind   string
		params []entity.Param
		play   func(g *game)
		winner int
		points int
	}{
		"secret": {
			kind: entity.QSecret, params: []entity.Param{numberSet(700, 900, 100)}, winner: 1, points: 800,
			play: func(g *game) { g.ok(g.host, entity.Action{Type: entity.ActionSecretPrice, Amount: 800}) },
		},
		"auction": {
			kind: entity.QStake, winner: 0, points: 400,
			play: func(g *game) {
				g.ok(g.host, entity.Action{Type: entity.ActionBid, Kind: entity.BidRaise, Amount: 400})
				g.ok(g.host, entity.Action{Type: entity.ActionBid, Kind: entity.BidPass})
			},
		},
		"no risk": {kind: entity.QNoRisk, winner: 0, points: 200, play: func(*game) {}},
	}
	for name, tc := range cases {
		for _, right := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				g := newGame(t, 2, []entity.Question{question(100, tc.kind, tc.params...)}, 0)
				g.setScores(1000, 1000)
				g.pick(0)
				tc.play(g)
				g.wantPhase(entity.PhaseQuestion)
				g.ok(g.host, entity.Action{Type: entity.ActionNext}) // read → the only one who may answer does
				g.ok(g.host, entity.Action{Type: entity.ActionJudge, Correct: right})
				g.end()

				want := ResultView{Name: g.players[tc.winner].Name, Edits: 1000}
				switch {
				case right:
					want.Place, want.Score, want.Right = 1, 1000+tc.points, 1
					want.BestRound, want.BestQuestion = inFirst(tc.points), inTheme(tc.points)
				case tc.kind == entity.QNoRisk: // wrong, but nothing is lost
					want.Place, want.Score, want.Wrong = 1, 1000, 1
				default:
					want.Place, want.Score, want.Wrong = 2, 1000-tc.points, 1
				}
				for _, got := range g.r.View(g.host).Results {
					if got.Name == want.Name && !reflect.DeepEqual(got, want) {
						t.Errorf("got %s, want %s", describe(got), describe(want))
					}
				}
			})
		}
	}
}

// Points given without a question are the round's, but nothing was answered.
func TestResultsSecretWithoutQuestion(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(300, entity.QSecretNoQuestion)}, 0)
	g.pick(0) // there is only one player to give it to
	g.wantResults(
		ResultView{Place: 1, Name: player2, Score: 300, BestRound: inFirst(300)},
		ResultView{Place: 2, Name: player1},
	)
}

// The showman may change their mind until the last answer is judged. Only the
// final verdict counts, in a question for everyone and in the final alike.
func TestResultsWrittenAndFinal(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, []entity.Question{question(200, entity.QForAll), question(100, "")}, 1)
	p := g.players
	g.pick(0)
	g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: "x"})
	g.ok(p[1], entity.Action{Type: entity.ActionWriteAnswer, Text: ""})
	g.judgeWritten(0, false)
	g.judgeWritten(0, true)
	g.judgeWritten(1, false)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 1, Amount: 50})
	g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
	g.ok(g.host, entity.Action{Type: entity.ActionNext}) // intro → stakes: there is one theme
	g.wantPhase(entity.PhaseFinalStake)
	g.ok(p[0], entity.Action{Type: entity.ActionStake, Amount: 150})
	g.ok(p[1], entity.Action{Type: entity.ActionStake, Amount: 50})
	g.ok(p[0], entity.Action{Type: entity.ActionWriteAnswer, Text: "x"})
	g.ok(p[1], entity.Action{Type: entity.ActionWriteAnswer, Text: "y"})
	g.judgeWritten(1, false)
	g.judgeWritten(1, true)
	g.judgeWritten(0, false)
	g.wantPhase(entity.PhaseAnswer)
	g.ok(g.host, entity.Action{Type: entity.ActionNext})
	g.wantResults(
		ResultView{
			Place: 1, Name: player2, Score: 100, Right: 1, Wrong: 1, Edits: 250,
			BestRound:    &BestRoundView{Name: finalName, Points: 50},
			BestQuestion: &BestQuestionView{Theme: "Финал А", Price: 50},
		},
		ResultView{
			Place: 2, Name: player1, Score: 50, Right: 1, Wrong: 1,
			BestRound: inFirst(200), BestQuestion: inTheme(200),
		},
	)
}

// Running out of time to speak is a wrong answer.
func TestResultsSpokenAnswerTimesOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 2, plain(1), 0)
		g.pick(0)
		g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
		g.ok(g.players[0], entity.Action{Type: entity.ActionBuzz})
		wait(frozenConfig().AnswerTime)
		g.wantPhase(entity.PhaseQuestion) // the others may answer now
		g.wantScores(-100, 0)
		g.wantResults(
			ResultView{Place: 1, Name: player2},
			ResultView{Place: 2, Name: player1, Score: -100, Wrong: 1},
		)
	})
}

// The answer may have been given, but nobody could judge it.
func TestResultsSpokenAnswerNobodyJudged(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(1), 0)
		g.with(func(r *Room) { r.cfg.OfflineTimeout = 2 * r.cfg.AnswerTime }) // the host keeps the place
		g.pick(0)
		g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
		g.ok(g.players[0], entity.Action{Type: entity.ActionBuzz})
		off[g.host]()
		wait(frozenConfig().AnswerTime)
		g.wantPhase(entity.PhaseAnswer)
		g.wantScores(0, 0)
		g.wantResults(
			ResultView{Place: 1, Name: player1},
			ResultView{Place: 1, Name: player2},
		)
	})
}

// ---- edits by hand ----

func TestResultsEditedScore(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	g.firstAnswers(0, verdictWrong)
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 0, Amount: 100}) // the answer was right after all
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 1, Amount: 500})
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 1, Amount: 0}) // a slip, put right
	g.wantResults(
		ResultView{Place: 1, Name: player1, Score: 100, Wrong: 1, Edits: 200},
		ResultView{Place: 2, Name: player2},
	)
	// The score may be put right after the end as well: places follow it.
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 1, Amount: 300})
	g.wantResults(
		ResultView{Place: 1, Name: player2, Score: 300, Edits: 300},
		ResultView{Place: 2, Name: player1, Score: 100, Wrong: 1, Edits: 200},
	)
}

// ---- leaving ----

func TestResultsFollowPlayerToAnotherSeat(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(4), 0)
	g.firstAnswers(0, verdictRight)
	g.firstAnswers(1, verdictRight)
	g.free(0)
	newcomer := join(t, g.r, "Новичок", entity.RoleViewer)
	g.sit(newcomer, 0)
	g.free(1)
	g.sit(g.players[0], 1)
	g.wantScores(0, 200)
	g.pick(2)
	g.ok(g.host, entity.Action{Type: entity.ActionOpenButtons})
	g.judgeOral(0, false)
	g.wantResults(
		ResultView{
			Place: 1, Name: player1, Score: 100, Right: 2, Wrong: 1, BestRound: inFirst(100), BestQuestion: inTheme(100),
		},
		ResultView{Place: 2, Name: "Новичок"},
		ResultView{Name: player2}, // was not at the table at the end
	)
}

// A player without a seat at the end has no place, however many points they
// had. What happens to seats after the end changes nothing.
func TestResultsPlayerGoneAtTheEnd(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, plain(2), 0)
	g.firstAnswers(0, verdictRight)
	g.free(0)
	want := []ResultView{
		{Place: 1, Name: player2},
		{Place: 1, Name: player3},
		{Name: player1, Score: 100, Right: 1, BestRound: inFirst(100), BestQuestion: inTheme(100)},
	}
	g.wantResults(want...)
	if last := g.lastFeed(); !strings.Contains(last, "Победители — Игрок2, Игрок3 (0)") {
		t.Errorf("feed ends with %q", last)
	}

	g.free(1)
	g.sit(g.players[0], 0)
	g.sit(join(t, g.r, "Опоздавший", entity.RoleViewer), 1)
	g.ok(g.host, entity.Action{Type: entity.ActionSetScore, Seat: 1, Amount: 9000})
	g.wantResults(want...)
}

// Offline is not gone: the seat waits for the results.
func TestResultsPlayerOfflineInFinal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(1), 1)
		g.setScores(100, 200)
		g.ok(g.host, entity.Action{Type: entity.ActionNextRound})
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		for i, c := range g.players {
			g.ok(c, entity.Action{Type: entity.ActionStake, Amount: 100 * (i + 1)})
		}
		for _, c := range g.players {
			g.ok(c, entity.Action{Type: entity.ActionWriteAnswer, Text: "x"})
		}
		off[g.players[1]]()
		wait(2 * awayTime)
		g.judgeWritten(0, true)
		g.judgeWritten(1, true)
		g.ok(g.host, entity.Action{Type: entity.ActionNext})
		res := g.r.View(g.host).Results
		if len(res) != 2 || res[0].Name != player2 || res[0].Place != 1 || res[0].Score != 400 {
			t.Fatalf("results = %+v", res)
		}
	})
}

// A player who takes over as the showman gives up the score, and the line in
// the results with it.
func TestResultsWithoutPlayerTurnedShowman(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 2, plain(2), 0)
		g.firstAnswers(0, verdictRight)
		off[g.host]()
		wait(awayTime)
		g.ok(g.players[0], entity.Action{Type: entity.ActionSeat, Role: entity.RoleShowman})
		g.host = g.players[0]
		g.wantResults(ResultView{Place: 1, Name: player2})
	})
}

// ---- who sees what, and the next game ----

func TestResultsSeenByEveryone(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(1), 0)
	g.firstAnswers(0, verdictRight)
	g.end()
	viewer := join(t, g.r, "Зритель", entity.RoleViewer)
	for _, c := range []*Client{g.host, g.players[0], g.players[1], viewer} {
		res := g.r.View(c).Results
		if len(res) != 2 {
			t.Fatalf("%s sees %+v", c.Name, res)
		}
		for _, v := range res {
			if v.IsMe != (v.Name == c.Name) {
				t.Errorf("%s: isMe = %v on the line of %s", c.Name, v.IsMe, v.Name)
			}
		}
	}
}

func TestResultsStartOverWithNewGame(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	g.firstAnswers(0, verdictRight)
	g.free(1)
	g.end()
	g.ok(g.host, entity.Action{Type: entity.ActionRestart})
	if res := g.r.View(g.host).Results; res != nil {
		t.Fatalf("results in the lobby: %+v", res)
	}
	g.ok(g.host, entity.Action{Type: entity.ActionStart})
	g.wantResults(ResultView{Place: 1, Name: player1})
}

// A round may have no name in the package.
func TestResultsUnnamedRound(t *testing.T) {
	t.Parallel()
	g := newGame(t, 1, plain(2), 0)
	g.with(func(r *Room) { r.rounds()[0].Name = "" })
	g.firstAnswers(0, verdictRight)
	g.wantResults(ResultView{
		Place: 1, Name: player1, Score: 100, Right: 1,
		BestRound: &BestRoundView{Name: "Раунд 1", Points: 100}, BestQuestion: inTheme(100),
	})
}
