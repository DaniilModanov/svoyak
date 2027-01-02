package game

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/siq"
)

// ---- harness ----

// save returns the room as it would be on disk.
func (g *game) save() []byte {
	g.t.Helper()
	s, _ := g.r.Save(-1)
	data, err := json.Marshal(s) //nolint:gosec // G117: пароль комнаты нужен и после перезапуска
	if err != nil {
		g.t.Fatal(err)
	}
	return data
}

// restore replaces the room with a saved one, as after a restart of the
// server: the clients find themselves by their tokens.
func (g *game) restore(data []byte) {
	g.t.Helper()
	var s Saved
	if err := json.Unmarshal(data, &s); err != nil {
		g.t.Fatal(err)
	}
	r, err := Restore(&s, g.r.pack, g.r.cfg.OfflineTimeout)
	if err != nil {
		g.t.Fatalf("restore: %v\n%s", err, data)
	}
	g.t.Cleanup(r.Close)
	g.r.Close()
	g.r = r
	back := func(c *Client) *Client {
		same := r.ClientByToken(c.Token)
		if same == nil || same.ID != c.ID {
			g.t.Fatalf("%s is not found by the token", c.Name)
		}
		return same
	}
	g.host = back(g.host)
	for i, c := range g.players {
		g.players[i] = back(c)
	}
}

// connect brings everybody online.
func (g *game) connect() {
	for _, c := range append([]*Client{g.host}, g.players...) {
		g.r.Subscribe(c)
	}
}

// ---- every stage ----

// Stages that several tests need.
const (
	choosing     = "choosing"
	reading      = "reading"
	answering    = "answer"
	auctionStage = "auction after a bid"
)

// stages brings a new game to each phase, some of them in several states.
func stages() map[string]func(t *testing.T) *game {
	out := timedPhases()
	then := func(kind string, moves ...func(g *game)) func(t *testing.T) *game {
		return func(t *testing.T) *game {
			t.Helper()
			g := newGame(t, 3, []entity.Question{question(100, kind, numberSet(100, 300, 100)), question(200, "")}, 3)
			g.setScores(1000, 700, 500)
			for _, move := range moves {
				move(g)
			}
			return g
		}
	}
	host := func(a Action) func(g *game) { return func(g *game) { g.ok(g.host, a) } }
	player := func(i int, a Action) func(g *game) { return func(g *game) { g.ok(g.players[i], a) } }
	pick, skip := host(Action{Type: ActionPick}), host(Action{Type: ActionNextRound})
	next := host(Action{Type: ActionNext})
	out[choosing] = then("")
	out["secret transfer"] = then(entity.QSecret, pick)
	out["secret price"] = then(entity.QSecret, pick, host(Action{Type: ActionTransfer, Seat: 1}))
	out["secret without question"] = then(entity.QSecretNoQuestion, pick,
		host(Action{Type: ActionTransfer, Seat: 1}), host(Action{Type: ActionSecretPrice, Amount: 200}))
	out[auctionStage] = then(entity.QStake, pick,
		player(0, Action{Type: ActionBid, Kind: BidRaise, Amount: 300}), player(1, Action{Type: ActionBid, Kind: BidPass}))
	out["second answer"] = then("", pick, host(Action{Type: ActionOpenButtons}), player(1, Action{Type: ActionBuzz}),
		host(Action{Type: ActionJudge}), player(2, Action{Type: ActionBuzz}), player(2, Action{Type: ActionSay, Text: "Кот"}))
	out["written, one answered"] = then(entity.QForAll, pick, player(2, Action{Type: ActionWriteAnswer, Text: "Пёс"}))
	out["written, one judged"] = then(entity.QForAll, pick, player(2, Action{Type: ActionWriteAnswer, Text: "Пёс"}),
		next, host(Action{Type: ActionJudgeWritten, Seat: 2, Correct: true}))
	out["final themes"] = then("", skip, next, host(Action{Type: ActionRemoveTheme, Theme: 1}))
	out["final, one stake"] = then("", skip, next, host(Action{Type: ActionRemoveTheme, Theme: 1}),
		host(Action{Type: ActionRemoveTheme}), player(0, Action{Type: ActionStake, Amount: 900}))
	out["results"] = then("", pick, host(Action{Type: ActionOpenButtons}), player(1, Action{Type: ActionBuzz}),
		host(Action{Type: ActionJudge, Correct: true}), func(g *game) { g.free(2) }, (*game).end)
	out["lobby again"] = then("", (*game).end, host(Action{Type: ActionRestart}))
	return out
}

// TestRestoreEveryStage: whatever everybody saw before the restart, they see
// after it, except that the game is on pause.
func TestRestoreEveryStage(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	seen := map[entity.Phase]bool{}
	t.Cleanup(func() { // after all the subtests
		for _, p := range []entity.Phase{
			entity.PhaseLobby, entity.PhaseRoundIntro, entity.PhaseChoose, entity.PhaseSecretTransfer,
			entity.PhaseSecretPrice, entity.PhaseAuction, entity.PhaseQuestion, entity.PhaseWritten,
			entity.PhaseWrittenJudge, entity.PhaseAnswer, entity.PhaseFinalRemove, entity.PhaseFinalStake, entity.PhaseGameOver,
		} {
			if !seen[p] {
				t.Errorf("phase %q is not checked", p)
			}
		}
	})
	for name, begin := range stages() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := begin(t)
				phase := g.phase()
				mu.Lock()
				seen[phase] = true
				mu.Unlock()
				data := g.save()
				if phase != entity.PhaseLobby && phase != entity.PhaseGameOver {
					g.pause() // the state to compare with
				}
				want := g.seen()
				time.Sleep(1000 * time.Hour) // the server is down
				g.restore(data)
				got := g.seen()
				for i := range want {
					if !reflect.DeepEqual(got[i], want[i]) {
						t.Errorf("view %d after restart:\n%+v\nbefore:\n%+v", i, got[i], want[i])
					}
				}
				g.checkViews()
			})
		})
	}
}

// seen is what everybody sees, without what a restart may change: who is
// online, the clock on the wall and the last words in the feed.
func (g *game) seen() []View {
	views := make([]View, 0, len(g.players)+1)
	for _, c := range append([]*Client{g.host}, g.players...) {
		v := g.r.View(c)
		v.ServerNow, v.Room.Online, v.Feed, v.ShowmanVote = 0, 0, nil, nil
		if v.Showman != nil {
			v.Showman.Online, v.Showman.FreesAt = false, 0
		}
		for i := range v.Seats {
			v.Seats[i].Online, v.Seats[i].FreesAt = false, 0
		}
		for i := range v.Viewers {
			v.Viewers[i].Online = false
		}
		views = append(views, v)
	}
	return views
}

// TestRestoredTimers: a timer has as much left as when the game was saved,
// starts when the showman resumes the game, and then does what it would have.
func TestRestoredTimers(t *testing.T) {
	t.Parallel()
	phases := timedPhases()
	manual := phases[answering]
	phases["manual answer"] = func(t *testing.T) *game {
		t.Helper()
		g := manual(t)
		g.with(func(r *Room) {
			r.cfg.ManualAnswer = true
			r.beginAnswer(0)
		})
		return g
	}
	for name, begin := range phases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := begin(t)
				g.with(func(r *Room) { r.cfg.OfflineTimeout = 9 * time.Hour })
				time.Sleep(time.Second)
				data, rest := g.save(), g.left()
				outcome := func() []View {
					wait(rest)
					views := g.seen()
					for i := range views {
						views[i].Deadline = 0
					}
					return views
				}
				want := outcome()

				g.restore(data)
				g.connect()
				time.Sleep(time.Hour) // people are gathering
				g.wantLeft(rest)
				g.resume()
				if got := outcome(); !reflect.DeepEqual(got, want) {
					t.Errorf("after restart:\n%+v\nwant:\n%+v", got, want)
				}
			})
		})
	}
}

// TestRestoreAtAnyMoment plays random games in which the server keeps being
// restarted. Nothing is lost on the way, and the game never gets stuck.
func TestRestoreAtAnyMoment(t *testing.T) {
	t.Parallel()
	kinds := []string{
		"", entity.QSecret, entity.QSecretNoQuestion, entity.QStake, entity.QStakeAll,
		entity.QNoRisk, entity.QForAll, entity.QForYourself,
	}
	qs := make([]entity.Question, 0, len(kinds))
	for _, k := range kinds {
		qs = append(qs, question(100, k, numberSet(100, 300, 100)))
	}
	for seed := range uint64(20) {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed, 10)) //nolint:gosec // G404: воспроизводимая случайность для теста
				g := newGame(t, 3, qs, 3)
				for step := range 150 {
					g.restartAfterMove(rng, step)
				}
			})
		})
	}
}

func (g *game) restartAfterMove(rng *rand.Rand, step int) {
	g.t.Helper()
	a := randomAction(rng, g)
	who := g.host
	if a.Type == ActionSeat || a.Type == ActionStake || a.Type == ActionWriteAnswer || a.Type == ActionBuzz ||
		a.Type == ActionSay {
		who = g.players[rng.IntN(3)]
	}
	g.try(who, a)
	when := fmt.Sprintf("step %d, after %+v and a restart", step, a)
	g.with(func(r *Room) { r.feed = nil }) // it only takes time here
	before := g.save()
	g.restore(before)
	g.with(func(r *Room) { r.feed = nil })
	if after := g.save(); !bytes.Equal(after, before) {
		g.t.Fatalf("%s:\n%s\nwas\n%s", when, after, before)
	}
	g.with(checkNotStuck(g.t, when))
	g.with(checkClock(g.t, when))
	g.with(checkRecords(g.t, when))
	g.try(g.host, Action{Type: ActionResume})
}

// ---- people ----

// TestRestartCostsNoSeat: the time the server was down does not count, and
// everybody has the whole timeout to come back.
func TestRestartCostsNoSeat(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 3, plain(2), 0)
		g.setScores(300, 200, 100)
		off[g.players[0]]()
		wait(awayTime - time.Second) // almost out
		data := g.save()
		time.Sleep(100 * time.Hour)

		g.restore(data)
		_, leave := g.r.Subscribe(g.host)
		defer leave()
		wait(10 * awayTime) // on pause seats are held
		g.wantSeat(g.players[0], 0)
		g.resume()
		wait(awayTime - time.Second)
		g.wantSeat(g.players[0], 0)
		g.wantScores(300, 200, 100)
		_, leaveToo := g.r.Subscribe(g.players[1])
		defer leaveToo()
		wait(2 * time.Second) // now those who never came back are out
		g.wantSeat(g.players[0], -1)
		g.wantSeat(g.players[1], 1)
	})
}

// TestShowmanDoesNotReturnAfterRestart: the game does not stay on pause for
// ever, somebody else may take the place and resume it.
func TestShowmanDoesNotReturnAfterRestart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 2, plain(2), 0)
		g.restore(g.save())
		_, leave := g.r.Subscribe(g.players[0])
		defer leave()
		sit := Action{Type: ActionSeat, Role: entity.RoleShowman}
		wait(awayTime - time.Second)
		g.fails(g.players[0], sit, "Во время игры")
		wait(2 * time.Second)
		g.ok(g.players[0], sit)
		g.ok(g.players[0], Action{Type: ActionResume})
	})
}

// TestRestoreLostSeat: a player who had lost the seat gets the score back
// after a restart too, but no second try at the same question.
func TestRestoreLostSeat(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	g.pick(0)
	g.ok(g.host, Action{Type: ActionOpenButtons})
	g.judgeOral(0, false)
	g.free(0)
	g.restore(g.save())
	if l := g.r.View(g.players[0]).Me.Left; l == nil || !l.ByShowman || l.Score != -100 {
		t.Fatalf("left = %+v", l)
	}
	g.sit(g.players[0], 0)
	g.resume()
	g.wantScores(-100, 0)
	g.fails(g.players[0], Action{Type: ActionBuzz}, "уже отвечали")
}

// TestRestoreFalseStart: the button stays blocked for what was left of it.
func TestRestoreFalseStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newGame(t, 2, plain(2), 0)
		g.pick(0)
		g.fails(g.players[0], Action{Type: ActionBuzz}, "Фальстарт")
		g.restore(g.save())
		time.Sleep(time.Minute)
		g.resume()
		g.ok(g.host, Action{Type: ActionOpenButtons})
		g.ok(g.players[0], Action{Type: ActionBuzz})
		if a := g.answerer(); a != -1 {
			t.Fatalf("answerer = %d: the button was not blocked", a)
		}
		time.Sleep(entity.DefaultConfig().FalseStart)
		g.ok(g.players[0], Action{Type: ActionBuzz})
		if a := g.answerer(); a != 0 {
			t.Fatalf("answerer = %d, want 0", a)
		}
	})
}

func TestRestoredRoomKeepsPasswordAndFeed(t *testing.T) {
	t.Parallel()
	r := testRoom()
	r.password = "тайна"
	if _, err := r.Join("Ведущий", entity.RoleShowman, r.password); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Save(-1)
	again, err := Restore(s, r.pack, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, err := again.Join("Анна", entity.RolePlayer, ""); !errors.Is(err, ErrPassword) {
		t.Errorf("join without the password: %v", err)
	}
	if len(again.feed) == 0 || again.feed[0] != r.feed[0] {
		t.Errorf("feed = %+v", again.feed)
	}
	if !again.MediaKeyOK(r.mediaKey) {
		t.Error("links to media do not work any more")
	}
}

// ---- saving ----

func TestSaveOnlyChanges(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	_, revision := g.r.Save(-1)
	if s, same := g.r.Save(revision); s != nil || same != revision {
		t.Fatal("saved again with no changes")
	}
	g.ok(g.host, Action{Type: ActionChat, Text: "привет"})
	s, _ := g.r.Save(revision)
	if s == nil || s.Feed[len(s.Feed)-1].Text != "привет" {
		t.Fatal("a chat message is not a change")
	}
}

// TestSuspend: from the moment the server begins to stop, no timer moves the
// game on, though it is still running.
func TestSuspend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, _ := onlineGame(t, 2, plain(2), 0)
		g.pick(0)
		g.ok(g.host, Action{Type: ActionOpenButtons})
		g.ok(g.players[0], Action{Type: ActionBuzz})
		_, revision := g.r.Save(-1)
		g.r.Suspend()
		if s, _ := g.r.Save(revision); s == nil {
			t.Error("not saved")
		}
		rest := g.left()
		time.Sleep(24 * time.Hour)
		g.restore(g.save())
		g.wantPhase(entity.PhaseQuestion)
		g.wantLeft(rest)
		g.wantScores(0, 0)
	})
}

// TestSuspendIsFinal: a request that is still running may write to the chat,
// but it cannot set the game going again.
func TestSuspendIsFinal(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(2), 0)
	g.pause()
	g.r.Suspend()
	g.fails(g.host, Action{Type: ActionResume}, "Сервер останавливается")
	g.fails(g.host, Action{Type: ActionNextRound}, "Сервер останавливается")
	g.ok(g.host, Action{Type: ActionChat, Text: "пока"})
	g.restore(g.save())
	g.resume()

	lobby := newGame(t, 2, plain(2), 0)
	lobby.end()
	lobby.ok(lobby.host, Action{Type: ActionRestart})
	lobby.r.Suspend()
	lobby.with(func(r *Room) {
		if r.paused {
			t.Error("there is no game to pause in the lobby")
		}
	})
	lobby.fails(lobby.host, Action{Type: ActionStart}, "Сервер останавливается")
}

// ---- damaged data ----

// TestRestoreRefusesDamage: a save that makes no sense is an error, not a
// panic now or in the middle of the game.
func TestRestoreRefusesDamage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stage string
		spoil func(s *Saved)
	}{
		"no room ID":           {choosing, func(s *Saved) { s.ID = "" }},
		"no media key":         {choosing, func(s *Saved) { s.MediaKey = "" }},
		"empty token":          {choosing, func(s *Saved) { s.Clients[0].Token = "" }},
		"same token twice":     {choosing, func(s *Saved) { s.Clients[0].Token = s.Clients[1].Token }},
		"unknown host":         {choosing, func(s *Saved) { s.Host = "x" }},
		"unknown showman":      {choosing, func(s *Saved) { s.Showman = "x" }},
		"unknown former":       {choosing, func(s *Saved) { s.Showman, s.Former = "", "x" }},
		"former and showman":   {choosing, func(s *Saved) { s.Former = s.Showman }},
		"former in a seat":     {choosing, func(s *Saved) { s.Showman, s.Former = "", s.Seats[0].Client }},
		"no seats":             {choosing, func(s *Saved) { s.Seats = nil }},
		"too many seats":       {choosing, func(s *Saved) { s.Seats = make([]savedSeat, 1000) }},
		"unknown player":       {choosing, func(s *Saved) { s.Seats[0].Client = "x" }},
		"player in two seats":  {choosing, func(s *Saved) { s.Seats[0].Client = s.Seats[1].Client }},
		"record of nobody":     {choosing, func(s *Saved) { s.Records[0].Client = "x" }},
		"two records":          {choosing, func(s *Saved) { s.Records[0].Client = s.Records[1].Client }},
		"unknown phase":        {choosing, func(s *Saved) { s.Phase = "x" }},
		"no such round":        {choosing, func(s *Saved) { s.Round = 7 }},
		"no such chooser":      {choosing, func(s *Saved) { s.Chooser = 7 }},
		"board in the final":   {choosing, func(s *Saved) { s.Round = 1 }},
		"phase of a question":  {choosing, func(s *Saved) { s.Phase = entity.PhaseQuestion }},
		"phase of the final":   {choosing, func(s *Saved) { s.Phase = entity.PhaseFinalRemove }},
		"intro without timer":  {"round intro", func(s *Saved) { s.Timer = nil }},
		"reading, no timer":    {reading, func(s *Saved) { s.Timer = nil }},
		"no such theme":        {reading, func(s *Saved) { s.Question.Theme = 7 }},
		"no such question":     {reading, func(s *Saved) { s.Question.Index = -1 }},
		"no such answerer":     {answering, func(s *Saved) { s.Question.Answerer = 7 }},
		"silence, no timer":    {answering, func(s *Saved) { s.Timer = nil }},
		"answer without timer": {"right answer", func(s *Saved) { s.Timer = nil }},
		"nobody to give to":    {"secret transfer", func(s *Saved) { s.Secret.Candidates = nil }},
		"secret to nobody":     {"secret price", func(s *Saved) { s.Secret.Recipient = -1 }},
		"no secret":            {"secret price", func(s *Saved) { s.Secret = nil }},
		"no auction":           {auctionStage, func(s *Saved) { s.Auction = nil }},
		"nobody's bid":         {auctionStage, func(s *Saved) { s.Auction.Turn = 9 }},
		"nobody writes":        {"question for all", func(s *Saved) { s.Written.Participants = nil }},
		"nobody to judge":      {"written, one judged", func(s *Saved) { s.Written.Participants = []int{-5} }},
		"final without turn":   {"final themes", func(s *Saved) { s.Final.Turn = 9 }},
		"final without theme":  {"final stakes", func(s *Saved) { s.Final.Theme = 9 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := stages()[c.stage](t)
			s, _ := g.r.Save(-1)
			c.spoil(s)
			r, err := Restore(s, g.r.pack, time.Hour)
			if !errors.Is(err, errSaveBroken) || r != nil {
				t.Fatalf("restored: %v", err)
			}
			if slices.ContainsFunc(s.Clients, func(sc savedClient) bool {
				return sc.Token != "" && strings.Contains(err.Error(), sc.Token)
			}) {
				t.Errorf("the error quotes a token: %v", err)
			}
		})
	}
}

func TestRestoreSurvivesPanic(t *testing.T) {
	t.Parallel()
	g := newGame(t, 2, plain(1), 0)
	s, _ := g.r.Save(-1)
	if _, err := Restore(s, &Pack{Archive: &siq.Archive{}}, time.Hour); !errors.Is(err, errSaveBroken) {
		t.Fatalf("err = %v", err)
	}
}
