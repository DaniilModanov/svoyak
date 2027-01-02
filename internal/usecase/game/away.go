package game

import (
	"slices"
	"time"

	"svoyak/internal/entity"
)

// This file decides when an absent participant loses their place. What that
// does to the game in progress is in flow.go (vacate).

// away is set while a participant has no connection open.
type away struct {
	timer *time.Timer   // nil — the countdown stands still during a pause
	until time.Time     // when the place is freed
	rest  time.Duration // what is left, if the countdown stands still
	// overdue: the time is up. The place is freed at once, or as soon as
	// seatHeld allows it.
	overdue bool
}

// left is what a participant who lost their place gets back on return.
type left struct {
	role      entity.Role
	byShowman bool // freed by hand, not by the timeout
	host      bool // the creator's rights went with the showman's place, see takeShowman
	score     int
	tried     *current // the question they have already answered, if any
}

// setAway starts the countdown for a participant with no open connections.
func (r *Room) setAway(c *Client) { r.countAway(c, r.cfg.OfflineTimeout) }

// countAway replaces the participant's countdown with one of length d.
func (r *Room) countAway(c *Client, d time.Duration) {
	c.setBack()
	if r.closed {
		return
	}
	a := &away{rest: d}
	c.away = a
	if r.awayHeld(c) {
		return
	}
	a.until = time.Now().Add(d)
	// c.away changes on return, so a timer that has fired but was waiting for
	// the lock while the participant came back does nothing.
	a.timer = time.AfterFunc(d, r.timerFunc(
		func() bool { return c.away == a },
		func() { a.overdue = true },
	))
}

// awayHeld: a pause also stops the countdown of absent players. People step
// away during a pause, and freeing a seat would move the game on. The showman's
// goes on: if they do not return, someone else must be able to resume the game.
func (r *Room) awayHeld(c *Client) bool { return r.paused && r.seatOf(c) >= 0 }

// syncAway stops and restarts the countdowns after a pause began or ended, or
// a participant changed places during one.
func (r *Room) syncAway() {
	for _, c := range r.clients {
		a := c.away
		if a == nil || a.overdue || r.awayHeld(c) == (a.timer == nil) {
			continue
		}
		rest := a.rest
		if a.timer != nil {
			rest = max(0, time.Until(a.until))
		}
		r.countAway(c, rest)
	}
}

func (c *Client) setBack() {
	if c.away == nil {
		return
	}
	if c.away.timer != nil {
		c.away.timer.Stop()
	}
	c.away = nil
}

func (c *Client) overdue() bool { return c != nil && c.away != nil && c.away.overdue }

// freesAt is when the participant's place is freed, unix ms. 0 — they are
// online, the game is paused, or the place is held for them past the timeout.
func (c *Client) freesAt() int64 {
	if c.away == nil || c.away.timer == nil || c.away.overdue {
		return 0
	}
	return c.away.until.UnixMilli()
}

// freeOverdue frees the places of everyone who has been away for too long.
// It runs after everything that changes the state: a place held in one phase
// may be freed in the next.
func (r *Room) freeOverdue() {
	r.syncAway()
	r.watchShowman()
	switch c := r.clients[r.showmanID]; {
	case c.overdue():
		r.systemf("%s не возвращается — место ведущего свободно", c.Name)
		r.freeShowman(c)
	case r.votePassed():
		r.systemf("Игроки проголосовали: место ведущего свободно, %s не в сети", c.Name)
		c.away.expire()
		r.freeShowman(c)
	}
	for i := range r.seats {
		if r.clients[r.seats[i].clientID].overdue() && !r.seatHeld(i) {
			r.systemf("%s не возвращается — место свободно", r.seatName(i))
			r.freeSeat(i)
		}
	}
	r.replaceHost()
}

// expire ends the countdown now, as if the time were up.
func (a *away) expire() {
	if a.timer != nil {
		a.timer.Stop()
	}
	a.overdue = true
}

// freeShowman takes the place from a showman who is away. It waits for them
// (formerID) until someone else takes it.
func (r *Room) freeShowman(c *Client) {
	r.showmanID, r.formerID = "", c.ID
	c.left = &left{role: entity.RoleShowman}
	r.watchShowman()
}

// returnShowman gives the place back to the participant it was freed from, if
// it is still free. Only a connection with their token gets here: a name proves
// nothing.
func (r *Room) returnShowman(c *Client) {
	if r.showmanID != "" || r.formerID != c.ID {
		return
	}
	r.takeShowman(c)
	r.systemf("%s возвращается на место ведущего", c.Name)
}

// takeShowman makes a participant the showman. The place waits for nobody any
// more. Whoever it was freed from also gets back the creator's rights that
// were lost with it, whoever has them now.
func (r *Room) takeShowman(c *Client) {
	if c.ID == r.formerID && c.left != nil && c.left.host {
		r.hostID = c.ID
	}
	r.showmanID, r.formerID = c.ID, ""
	c.left = nil
}

// seatHeld reports that the game is not waiting for this player, and freeing
// the seat now would only take away what they have already played for: an
// answer that is to be judged, or a line in the results.
//
// During a pause every seat is held.
func (r *Room) seatHeld(i int) bool {
	if r.paused {
		return true
	}
	switch r.phase {
	case entity.PhaseWritten:
		return r.isWrittenParticipant(i) && r.seats[i].answerSet
	case entity.PhaseWrittenJudge:
		return r.isWrittenParticipant(i)
	case entity.PhaseQuestion:
		return r.answerWaits() && r.cur.answerer == i
	case entity.PhaseAnswer:
		return r.fin != nil
	case entity.PhaseGameOver:
		return true
	case entity.PhaseLobby, entity.PhaseRoundIntro, entity.PhaseChoose, entity.PhaseSecretTransfer,
		entity.PhaseSecretPrice, entity.PhaseAuction, entity.PhaseFinalRemove, entity.PhaseFinalStake:
	}
	return false
}

// freeSeat takes the seat from its player, who stays in the room as a viewer.
func (r *Room) freeSeat(i int) *left {
	s := r.seats[i]
	l := &left{role: entity.RolePlayer, score: s.score}
	if s.tried {
		l.tried = r.cur
	}
	r.clients[s.clientID].left = l
	r.vacate(i)
	return l
}

// takeSeat puts a participant in a free seat. A player who lost their seat
// during this game gets the score back.
func (r *Room) takeSeat(c *Client, i int) {
	s := seat{clientID: c.ID, name: c.Name}
	if l := c.left; l != nil && l.role == entity.RolePlayer {
		s.score = l.score
		s.tried = l.tried != nil && l.tried == r.cur
	}
	c.left = nil
	r.seats[i] = s
	if r.phase != entity.PhaseLobby {
		r.ensureChooser() // everyone had left, and there was nobody to choose
	}
	if !r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) { // before the start or after the end is not playing
		r.enroll(c)
	}
}

// resetScores starts the count anew, also for those who may yet return.
func (r *Room) resetScores() {
	for i := range r.seats {
		r.seats[i].score = 0
	}
	for _, c := range r.clients {
		if c.left != nil {
			c.left.score = 0
		}
	}
}

// replaceHost passes the creator's rights (starting a new game) on, if the
// creator has been away for too long: to the showman or else to a player.
func (r *Room) replaceHost() {
	c := r.clients[r.hostID]
	if !c.overdue() {
		return
	}
	ids := []string{r.showmanID}
	for _, s := range r.seats {
		ids = append(ids, s.clientID)
	}
	if i := slices.IndexFunc(ids, r.online); i >= 0 {
		if c.left != nil && c.left.role == entity.RoleShowman {
			c.left.host = true
		}
		r.hostID = ids[i]
		r.systemf("Новую игру теперь может начать %s", r.clients[r.hostID].Name)
	}
}
