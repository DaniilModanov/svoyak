package game

import (
	"testing"
	"testing/synctest"
	"time"

	"svoyak/internal/entity"
)

const (
	emptyTTL = 30 * time.Minute
	quietTTL = 12 * time.Hour
)

func (g *game) wantIdle(why string) {
	g.t.Helper()
	if !g.r.Idle(emptyTTL, quietTTL) {
		g.t.Fatalf("the room is kept, although %s", why)
	}
}

func (g *game) wantInUse(why string) {
	g.t.Helper()
	if g.r.Idle(emptyTTL, quietTTL) {
		g.t.Fatalf("the room is given up, although %s", why)
	}
}

// TestIdleViewerDoesNotHoldRoom: a stranger with an open page is not a game.
func TestIdleViewerDoesNotHoldRoom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 1, plain(1), 0)
		viewer, err := g.r.Join("Зритель", entity.RoleViewer, "")
		if err != nil {
			t.Fatal(err)
		}
		_, leave := g.r.Subscribe(viewer)
		wait(emptyTTL + time.Minute)
		g.wantInUse("the table is online")

		for _, unsubscribe := range off {
			unsubscribe()
		}
		wait(emptyTTL - time.Minute)
		g.ok(viewer, entity.Action{Type: entity.ActionChat, Text: "ау"})
		_, again := g.r.Subscribe(viewer)
		g.wantInUse("the table may still come back")
		wait(2 * time.Minute)
		g.wantIdle("only a viewer has been here for too long")
		leave()
		again()
		g.r.Close()
	})
}

// TestIdleQuietTable: pages left open do not hold a room forever, any move of
// the table does.
func TestIdleQuietTable(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g, off := onlineGame(t, 1, plain(1), 0)
		wait(quietTTL - time.Minute)
		g.wantInUse("quiet, but not for long")
		if g.r.Do(g.players[0], entity.Action{Type: "нет такого"}) == nil {
			t.Fatal("unknown action accepted")
		}
		g.ok(g.host, entity.Action{Type: entity.ActionChat, Text: "скоро начнём"})
		wait(quietTTL - time.Minute)
		g.wantInUse("the showman has said something")
		wait(2 * time.Minute)
		g.wantIdle("nobody has done anything for too long")
		for _, unsubscribe := range off {
			unsubscribe()
		}
		g.r.Close()
	})
}

// TestCloseEndsStreams: whoever still watches a closed room is let go.
func TestCloseEndsStreams(t *testing.T) {
	t.Parallel()
	g := newGame(t, 1, plain(1), 0)
	updates, leave := g.r.Subscribe(g.host)
	g.r.Close()
	timeout := time.After(time.Second)
	for open := true; open; {
		select {
		case _, open = <-updates:
		case <-timeout:
			t.Fatal("updates of a closed room stay open")
		}
	}
	leave()
	late, leaveLate := g.r.Subscribe(g.host)
	if _, open := <-late; open {
		t.Error("a new subscription to a closed room is open")
	}
	leaveLate()
}
