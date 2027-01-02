package game

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
)

// ---- harness ----

func (g *game) connectOne(c *Client) (leave func()) {
	g.t.Helper()
	_, leave = g.r.Subscribe(c)
	return leave
}

// drop breaks all the connections of a participant.
func (g *game) drop(c *Client) {
	g.with(func(r *Room) {
		c.conns = 0
		clear(c.subs)
		r.setAway(c)
		r.freeOverdue()
	})
}

// voteID is the vote everybody at the table sees now, "" if there is none.
func (g *game) voteID() string {
	v := g.r.View(g.players[0]).ShowmanVote
	if v == nil {
		return ""
	}
	return v.ID
}

func (g *game) vote(c *Client) {
	g.t.Helper()
	g.ok(c, entity.Action{Type: entity.ActionVoteShowman, Vote: g.voteID()})
}

func (g *game) wantVote(votes, needed int) {
	g.t.Helper()
	v := g.r.View(g.players[0]).ShowmanVote
	if v == nil || v.Votes != votes || v.Needed != needed {
		g.t.Fatalf("vote = %+v, want %d of %d", v, votes, needed)
	}
}

// wantShowman checks who has the place; nil — it is free.
func (g *game) wantShowman(want *Client) {
	g.t.Helper()
	g.with(func(r *Room) {
		id := ""
		if want != nil {
			id = want.ID
		}
		if r.showmanID != id {
			g.t.Fatalf("showman = %+v, want %+v", r.clients[r.showmanID], want)
		}
		if r.showmanID != "" && r.formerID != "" {
			g.t.Fatal("the place is taken, but still waits for the former showman")
		}
	})
}

func (g *game) wantHost(want *Client) {
	g.t.Helper()
	if !g.r.View(want).Me.IsHost {
		g.t.Fatalf("%s may not start the game", want.Name)
	}
}

// voteOut drops the showman's connection and has the first two players vote.
func (g *game) voteOut(off map[*Client]func()) {
	g.t.Helper()
	off[g.host]()
	wait(voteDelay)
	g.vote(g.players[0])
	g.vote(g.players[1])
	g.wantShowman(nil)
}

// toLobby ends the game and prepares a new one.
func (g *game) toLobby() {
	g.t.Helper()
	g.end()
	g.ok(g.host, entity.Action{Type: entity.ActionRestart})
	g.wantPhase(entity.PhaseLobby)
}

func inBubble(t *testing.T, players int, check func(g *game, off map[*Client]func())) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, players, plain(3), 0)
		check(g, off)
	})
}

func becomeShowman() entity.Action {
	return entity.Action{Type: entity.ActionSeat, Role: entity.RoleShowman}
}

// ---- the vote ----

func TestVoteOpensAfterDelay(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		p := g.players
		off[g.host]()
		wait(voteDelay - time.Millisecond)
		if g.voteID() != "" {
			t.Fatal("the vote is open too early")
		}
		early := entity.Action{Type: entity.ActionVoteShowman}
		g.with(func(r *Room) { early.Vote = r.vote.id })
		g.fails(p[0], early, "уже закончилось")

		// A page reload starts the delay anew.
		off[g.host] = g.connectOne(g.host)
		off[g.host]()
		wait(voteDelay - time.Millisecond)
		if g.voteID() != "" {
			t.Fatal("a reload did not restart the delay")
		}
		wait(time.Millisecond)
		g.wantVote(0, 2)
	})
}

func TestVoteMajority(t *testing.T) {
	t.Parallel()
	for players, needed := range map[int]int{1: 1, 2: 2, 3: 2, 4: 3, 5: 3} {
		inBubble(t, players, func(g *game, off map[*Client]func()) {
			p := g.players
			off[g.host]()
			wait(voteDelay)
			for i := range needed {
				g.wantVote(i, needed)
				g.wantShowman(g.host)
				g.vote(p[i])
			}
			g.wantShowman(nil)
			if v := g.r.View(p[0]); v.ShowmanVote != nil || v.Showman != nil {
				t.Fatalf("after the vote: %+v, %+v", v.ShowmanVote, v.Showman)
			}
			g.wantHost(p[0])
			g.ok(p[needed-1], becomeShowman())
			g.wantShowman(p[needed-1])
		})
	}
}

func TestVoteRefusals(t *testing.T) {
	t.Parallel()
	inBubble(t, 4, func(g *game, off map[*Client]func()) {
		p := g.players
		viewer := join(t, g.r, "Зритель", entity.RoleViewer)
		defer g.connectOne(viewer)()
		off[p[3]]()
		off[g.host]()
		wait(voteDelay)
		a := entity.Action{Type: entity.ActionVoteShowman, Vote: g.voteID()}
		g.fails(viewer, a, "только игроки")
		g.fails(p[3], a, "только игроки")
		g.fails(g.host, a, "только игроки")
		g.fails(p[0], entity.Action{Type: entity.ActionVoteShowman}, "уже закончилось")
		g.wantVote(0, 2)
		if g.r.View(viewer).ShowmanVote.CanVote || !g.r.View(p[0]).ShowmanVote.CanVote {
			t.Fatal("the button is shown to the wrong people")
		}

		g.ok(p[0], a)
		g.fails(p[0], a, "уже проголосовали")
		g.wantVote(1, 2)
		if !g.r.View(p[0]).ShowmanVote.Voted || g.r.View(p[1]).ShowmanVote.Voted {
			t.Fatal("wrong people are told that they have voted")
		}

		// A second tab is not a second vote.
		defer g.connectOne(p[0])()
		g.fails(p[0], a, "уже проголосовали")
		g.ok(p[1], a)
		g.wantShowman(nil)
		g.fails(p[2], a, "уже закончилось")
	})
}

func TestVoteIsRecounted(t *testing.T) {
	t.Parallel()
	inBubble(t, 4, func(g *game, off map[*Client]func()) {
		p := g.players
		g.toLobby()
		off[g.host]()
		wait(voteDelay)
		g.vote(p[0])
		g.wantVote(1, 3)

		off[p[0]]() // the voter leaves and comes back with the vote
		g.wantVote(0, 2)
		off[p[0]] = g.connectOne(p[0])
		g.wantVote(1, 3)

		g.ok(p[0], entity.Action{Type: entity.ActionSeat, Role: entity.RoleViewer}) // the same by standing up
		g.wantVote(0, 2)
		g.sit(p[0], 0)
		g.wantVote(1, 3)

		g.ok(p[3], entity.Action{Type: entity.ActionSeat, Role: entity.RoleViewer})
		g.wantVote(1, 2)
		newcomer := join(t, g.r, "Новый", entity.RolePlayer)
		g.wantVote(1, 2) // has not connected yet
		leave := g.connectOne(newcomer)
		g.wantVote(1, 3)
		leave()
		g.wantVote(1, 2)
		g.vote(p[1])
		g.wantShowman(nil)
	})
}

// The one whose vote was missing leaves, and the others are a majority now.
func TestVotePassesWhenOthersLeave(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(g *game, off map[*Client]func()){
		"offline": func(g *game, off map[*Client]func()) { off[g.players[1]]() },
		"stands up": func(g *game, _ map[*Client]func()) {
			g.ok(g.players[1], entity.Action{Type: entity.ActionSeat, Role: entity.RoleViewer})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inBubble(t, 2, func(g *game, off map[*Client]func()) {
				g.toLobby()
				off[g.host]()
				wait(voteDelay)
				g.vote(g.players[0])
				g.wantShowman(g.host)
				leave(g, off)
				g.wantShowman(nil)
				g.wantHost(g.players[0])
			})
		})
	}
}

// With nobody left to vote nothing passes: the timeout decides, as before.
func TestNobodyLeftToVote(t *testing.T) {
	t.Parallel()
	inBubble(t, 3, func(g *game, off map[*Client]func()) {
		p := g.players
		off[g.host]()
		wait(voteDelay)
		g.vote(p[0])
		off[p[0]]()
		off[p[1]]()
		g.wantVote(0, 1)
		off[p[2]]()
		g.wantVote(0, 0)
		g.wantShowman(g.host)
		wait(awayTime - voteDelay - time.Millisecond)
		g.wantShowman(g.host)
		wait(time.Millisecond)
		g.wantShowman(nil)
	})
}

func TestShowmanReturnsBeforeVotePasses(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		p := g.players
		off[g.host]()
		wait(voteDelay)
		old := g.voteID()
		g.vote(p[0])
		off[g.host] = g.connectOne(g.host)
		g.wantShowman(g.host)
		g.wantHost(g.host)
		late := entity.Action{Type: entity.ActionVoteShowman, Vote: old}
		g.fails(p[1], late, "уже закончилось")

		// The next absence starts from no votes, and the old press is not for it.
		off[g.host]()
		wait(voteDelay)
		g.wantVote(0, 2)
		g.fails(p[1], late, "уже закончилось")
		g.vote(p[1])
		g.wantShowman(g.host)
		g.wantVote(1, 2)
	})
}

// While the server stops, the players lose their connections one by one. The
// last of them must not turn into a majority.
func TestStoppingServerPassesNoVote(t *testing.T) {
	t.Parallel()
	inBubble(t, 3, func(g *game, off map[*Client]func()) {
		p := g.players
		off[g.host]()
		wait(voteDelay)
		g.vote(p[0])
		g.r.Suspend()
		g.fails(p[1], entity.Action{Type: entity.ActionVoteShowman, Vote: g.voteID()}, "Сервер останавливается")
		off[p[1]]()
		off[p[2]]()
		g.wantShowman(g.host)
		g.restore(g.save())
		g.wantShowman(g.host)
	})
}

// ---- the former showman comes back ----

func TestShowmanReturnsToFreePlace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ byVote, inLobby, restart bool }{
		{false, false, false},
		{false, false, true},
		{false, true, false},
		{false, true, true},
		{true, false, false},
		{true, false, true},
		{true, true, false},
		{true, true, true},
	} {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			t.Parallel()
			inBubble(t, 2, func(g *game, off map[*Client]func()) {
				if c.inLobby {
					g.toLobby()
				}
				if c.byVote {
					g.voteOut(off)
				} else {
					off[g.host]()
					wait(awayTime)
				}
				g.wantShowman(nil)
				g.wantHost(g.players[0])
				if c.restart {
					g.restore(g.save())
					g.connectOne(g.players[0])
				}
				g.connectOne(g.host)
				g.wantReturned()
				g.try(g.host, entity.Action{Type: entity.ActionResume})
				if c.inLobby {
					g.ok(g.host, entity.Action{Type: entity.ActionStart})
				} else {
					g.pick(0)
				}
			})
		})
	}
}

// wantReturned: the former showman has everything they had.
func (g *game) wantReturned() {
	g.t.Helper()
	g.wantShowman(g.host)
	g.wantHost(g.host)
	if me := g.r.View(g.host).Me; me.Role != entity.RoleShowman || me.Left != nil {
		g.t.Fatalf("me = %+v", me)
	}
	if g.r.View(g.players[0]).Me.IsHost {
		g.t.Fatal("two people have the creator's rights")
	}
}

// From the report of a tester: the showman does not get through in the whole timeout after a
// restart of the server.
func TestShowmanReturnsLateAfterRestart(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, _ map[*Client]func()) {
		g.toLobby()
		g.restore(g.save())
		for _, c := range g.players {
			g.connectOne(c)
		}
		wait(awayTime + time.Minute)
		g.wantShowman(nil)
		g.wantHost(g.players[0])
		g.connectOne(g.host)
		g.wantShowman(g.host)
		g.wantHost(g.host)
	})
}

// The creator's rights come back only to whom they were taken from.
func TestReturningShowmanTakesNoRightsFromCreator(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := testRoom()
		t.Cleanup(r.Close)
		creator := join(t, r, "Создатель", entity.RolePlayer)
		g := &game{t: t, r: r, host: join(t, r, "Ведущий", entity.RoleShowman), players: []*Client{creator}}
		g.connectOne(creator)
		g.connectOne(g.host)()
		wait(voteDelay)
		g.vote(creator)
		g.wantShowman(nil)
		g.connectOne(g.host)
		g.wantShowman(g.host)
		g.wantHost(creator)
	})
}

// Whoever takes the place ends the claim of the former showman for good, and
// has one of their own if the place is freed from them.
func TestShowmanReturnsToTakenPlace(t *testing.T) {
	t.Parallel()
	inBubble(t, 3, func(g *game, off map[*Client]func()) {
		p := g.players
		g.toLobby()
		g.voteOut(off)
		g.ok(p[1], becomeShowman())
		back := g.connectOne(g.host)
		g.wantShowman(p[1])
		if me := g.r.View(g.host).Me; me.Role != entity.RoleViewer || me.IsHost ||
			me.Left == nil || me.Left.Role != entity.RoleShowman {
			t.Fatalf("me = %+v", me)
		}
		g.fails(g.host, becomeShowman(), "занято")

		// The place is free again, but it was freed from someone else.
		off[p[1]]()
		wait(awayTime)
		g.wantShowman(nil)
		back()
		g.connectOne(g.host)
		g.wantShowman(nil)
		g.connectOne(p[1])
		g.wantShowman(p[1])
	})
}

// Those who gave the place up, or have chosen another one, do not get it back.
func TestNoReturnForThoseWhoLeftOnPurpose(t *testing.T) {
	t.Parallel()
	viewer := entity.Action{Type: entity.ActionSeat, Role: entity.RoleViewer}
	for name, c := range map[string]struct {
		leave func(g *game, off map[*Client]func())
		role  entity.Role
	}{
		"stood up": {func(g *game, off map[*Client]func()) {
			g.ok(g.host, viewer)
			off[g.host]()
			wait(awayTime)
		}, entity.RoleViewer},
		"sat down as a player meanwhile": {func(g *game, off map[*Client]func()) {
			g.ok(g.players[2], viewer)
			g.voteOut(off)
			g.sit(g.host, 2) // a request needs no open stream
		}, entity.RoleViewer}, // and the seat is lost too: nobody has come
		"said to be a viewer": {func(g *game, off map[*Client]func()) {
			g.voteOut(off)
			g.ok(g.host, viewer)
		}, entity.RoleViewer},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inBubble(t, 3, func(g *game, off map[*Client]func()) {
				g.toLobby()
				c.leave(g, off)
				g.connectOne(g.host)
				g.wantShowman(nil)
				if role := g.r.View(g.host).Me.Role; role != c.role {
					t.Fatalf("role = %q, want %q", role, c.role)
				}
			})
		})
	}
}

// Someone with the same name and no token is someone else.
func TestNameReturnsNoPlace(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		g.voteOut(off)
		impostor := join(t, g.r, g.host.Name, entity.RoleViewer)
		g.connectOne(impostor)
		g.wantShowman(nil)
		g.connectOne(g.host)
		g.wantShowman(g.host)
	})
}

// A newcomer who asks for the free place at the door takes it like anyone else.
func TestNewcomerTakesFreedPlace(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		g.voteOut(off)
		newcomer := join(t, g.r, "Новый", entity.RoleShowman)
		g.connectOne(g.host)
		g.wantShowman(newcomer)
		wait(voteDelay) // has not opened the page: the players may vote again
		g.wantVote(0, 2)
	})
}

// ---- pause and restart ----

func TestVoteOnPause(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		p := g.players
		g.pick(0)
		g.pause()
		g.voteOut(off)
		g.fails(p[0], entity.Action{Type: entity.ActionResume}, "только ведущий")
		g.ok(p[0], becomeShowman())
		g.ok(p[0], entity.Action{Type: entity.ActionResume})
		g.ok(p[0], entity.Action{Type: entity.ActionOpenButtons})
		g.ok(p[1], entity.Action{Type: entity.ActionBuzz})
		g.ok(p[0], entity.Action{Type: entity.ActionJudge, Correct: true})
		g.wantPhase(entity.PhaseAnswer)
	})
}

// A restart is a new absence for everybody: votes start from zero.
func TestVoteInRestoredGame(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		off[g.host]()
		wait(voteDelay)
		old := entity.Action{Type: entity.ActionVoteShowman, Vote: g.voteID()}
		g.vote(g.players[0])
		g.restore(g.save())
		p := g.players
		for _, c := range p {
			g.connectOne(c)
		}
		if g.voteID() != "" {
			t.Fatal("the vote is open right after the restart")
		}
		wait(voteDelay)
		g.wantVote(0, 2)
		g.fails(p[1], old, "уже закончилось")
		g.vote(p[0])
		g.vote(p[1])
		g.wantShowman(nil)
		g.ok(p[1], becomeShowman())
		g.ok(p[1], entity.Action{Type: entity.ActionResume})
		g.ok(p[1], entity.Action{Type: entity.ActionPick})
	})
}

// TestRestoreSaveWithoutFormer: saves of the version before the vote do not
// say whose the free place was. They load, and it is taken by hand as then.
func TestRestoreSaveWithoutFormer(t *testing.T) {
	t.Parallel()
	inBubble(t, 2, func(g *game, off map[*Client]func()) {
		g.voteOut(off)
		s, _ := g.r.Save(-1)
		if s.Former != g.host.ID {
			t.Fatalf("former = %q", s.Former)
		}
		s.Former = ""
		for _, c := range s.Clients {
			if c.Left != nil {
				c.Left.Host = false
			}
		}
		data, err := json.Marshal(s) //nolint:gosec // G117: как в настоящем сохранении
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("former")) {
			t.Fatal("the save has a field that version did not know")
		}
		g.restore(data)
		g.connectOne(g.host)
		g.wantShowman(nil)
		g.ok(g.host, becomeShowman())
		g.resume()
	})
}

// ---- every stage ----

// TestGameGoesOnAfterVote: whatever the game was doing, on pause or not, a new
// showman takes over and plays it to the end.
func TestGameGoesOnAfterVote(t *testing.T) {
	t.Parallel()
	all := stages()
	all["picture wait"] = func(t *testing.T) *game {
		t.Helper()
		g := newGame(t, 3, []entity.Question{withMedia(question(100, "")), question(200, "")}, 3)
		g.setScores(1000, 700, 500)
		return g
	}
	for name, begin := range all {
		for _, paused := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, pause %v", name, paused), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					g := begin(t)
					// On pause the wait stands still, otherwise it would end before the vote.
					if paused {
						if name == "picture wait" {
							g.connectOne(g.host) // nobody here means nobody to wait for
							g.pickPicture()
						}
						g.try(g.host, entity.Action{Type: entity.ActionPause})
					}
					g.loseShowman()
					if name == "picture wait" && !paused {
						g.pickPicture()
					}
					g.replaceShowman()
					g.try(g.host, entity.Action{Type: entity.ActionResume})
					g.playToEnd(name)
				})
			})
		}
	}
}

// loseShowman: everybody is here, except the showman, and may vote now.
func (g *game) loseShowman() {
	g.t.Helper()
	for _, c := range g.players {
		g.connectOne(c)
	}
	g.drop(g.host)
	wait(voteDelay)
}

// pickPicture opens a question that waits for its picture to load.
func (g *game) pickPicture() {
	g.t.Helper()
	g.pick(0)
	g.with(func(r *Room) {
		if r.loading() == nil {
			g.t.Fatal("the question does not wait for the picture")
		}
	})
}

// replaceShowman has the showman voted out and a viewer take the place.
func (g *game) replaceShowman() {
	g.t.Helper()
	viewer := join(g.t, g.r, "Зритель", entity.RoleViewer)
	g.connectOne(viewer)
	before := g.phase()
	for _, c := range g.players {
		if g.seat(c) >= 0 && g.voteID() != "" {
			g.vote(c)
		}
	}
	g.wantShowman(nil)
	g.wantPhase(before)
	g.with(checkNotStuck(g.t, "without a showman"))
	g.checkViews()
	g.ok(viewer, becomeShowman())
	g.with(checkNotStuck(g.t, "with a new showman"))
	g.host = viewer
}

func (g *game) playToEnd(name string) {
	g.t.Helper()
	rng := rand.New(rand.NewPCG(60, 60)) //nolint:gosec // G404: воспроизводимая случайность для теста
	started := g.phase() != entity.PhaseGameOver
	for range 3000 {
		if started && g.phase() == entity.PhaseGameOver {
			return
		}
		a := randomAction(rng, g)
		who := g.host
		if slices.Contains([]entity.ActionType{
			entity.ActionSeat, entity.ActionStake, entity.ActionWriteAnswer, entity.ActionBuzz, entity.ActionSay,
		}, a.Type) {
			who = g.players[rng.IntN(len(g.players))]
		}
		g.try(who, a)
		g.with(checkNotStuck(g.t, name))
		started = started || g.phase() != entity.PhaseGameOver
		wait(time.Second)
	}
	g.t.Fatalf("%s: the game is stuck in %s", name, g.phase())
}

// ---- races ----

// TestOneShowmanAfterRace: two players take the free place at the moment the
// former showman comes back. Somebody gets it, and only one of them.
func TestOneShowmanAfterRace(t *testing.T) {
	t.Parallel()
	won := map[string]int{}
	for round := range 300 {
		g := newGame(t, 3, plain(1), 0)
		g.connect()
		g.drop(g.host)
		g.with(func(r *Room) { // as after the vote or the timeout
			g.host.away.expire()
			r.freeOverdue()
		})
		g.wantShowman(nil)
		var wg sync.WaitGroup
		start := make(chan struct{})
		runners := []func(){
			func() { g.r.Subscribe(g.host) },
			func() { g.try(g.players[0], becomeShowman()) },
			func() { g.try(g.players[1], becomeShowman()) },
		}
		for i := range runners { // the last goroutine tends to run first
			wg.Go(func() {
				<-start
				runners[(i+round)%len(runners)]()
			})
		}
		close(start)
		wg.Wait()

		v := g.r.View(g.players[2])
		if v.Showman == nil {
			t.Fatal("nobody is the showman")
		}
		won[v.Showman.Name]++
		var showmen []string
		for _, c := range append([]*Client{g.host}, g.players...) {
			if me := g.r.View(c).Me; me.Role == entity.RoleShowman {
				showmen = append(showmen, c.Name)
			}
		}
		if len(showmen) != 1 || showmen[0] != v.Showman.Name {
			t.Fatalf("showmen: %v, shown: %s", showmen, v.Showman.Name)
		}
		if back := g.r.View(g.host).Me; back.IsHost != (back.Role == entity.RoleShowman) {
			t.Fatalf("the former showman: %+v", back)
		}
		g.r.Close()
	}
	t.Logf("who got the place: %v", won)
}

// TestConcurrentVoting runs everything at once for the race detector: votes,
// the showman coming and going, players changing places.
func TestConcurrentVoting(t *testing.T) {
	t.Parallel()
	g := newGame(t, 3, plain(2), 0)
	g.connect()
	g.drop(g.host)
	var wg sync.WaitGroup
	done := make(chan struct{})
	passed := 0
	wg.Go(func() {
		defer close(done)
		for round := range 200 {
			if g.flicker(time.Duration(round%5) * 300 * time.Microsecond) {
				passed++
			}
		}
	})
	for _, c := range g.players {
		wg.Go(func() { g.keepVoting(c, done) })
	}
	wg.Wait()
	if passed == 0 {
		t.Error("no vote has passed")
	}
	g.connect()
	g.with(checkNotStuck(t, "at the end"))
	g.wantShowman(g.host)
	if g.voteID() != "" {
		t.Fatal("a vote goes on with the showman online")
	}
}

// flicker has the showman come and leave, opens the vote without the delay and
// reports whether it has passed after d.
func (g *game) flicker(d time.Duration) (passed bool) {
	g.connectOne(g.host)()
	g.with(func(r *Room) {
		if r.vote != nil {
			r.vote.open = true
		}
	})
	time.Sleep(d)
	g.with(func(r *Room) { passed = r.showmanID == "" })
	return passed
}

func (g *game) keepVoting(c *Client, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		default:
		}
		if v := g.r.View(c).ShowmanVote; v != nil {
			g.try(c, entity.Action{Type: entity.ActionVoteShowman, Vote: v.ID})
		}
		g.try(c, entity.Action{Type: entity.ActionSeat, Role: entity.RolePlayer, Seat: 0})
	}
}
