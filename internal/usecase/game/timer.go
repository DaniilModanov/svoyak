package game

import (
	"errors"
	"time"

	"svoyak/internal/entity"
)

// This file is about the clock: the one timer that moves the game on by itself,
// and how the showman holds it. How long the phases last is set in entity.Config.

var (
	errPaused       = errors.New("Игра на паузе")
	errStopping     = errors.New("Сервер останавливается")
	errTimerGone    = errors.New("Этот таймер уже закончился")
	errTimeAddedMax = errors.New("Больше времени к этому таймеру не добавить — поставьте паузу")
)

const (
	addTimeStep = 10 * time.Second
	maxAddTime  = 2 * time.Minute // к одному таймеру за всё время
)

// ---- таймер фазы ----

// countdown is the timer of the current phase.
type countdown struct {
	id    int           // tells this timer from the next one, also after a pause
	full  time.Duration // what the bar shows as 100 %
	added time.Duration
	until time.Time     // when it ends; zero while it stands still
	rest  time.Duration // what is left; valid while it stands still
	fn    func()        // nil — it is only shown, the showman decides
	clock *time.Timer
	load  *loading // not nil — it is the wait for media, see loading.go
}

// setTimer запускает таймер фазы. Предыдущий таймер отменяется. На паузе новый
// таймер ждёт продолжения игры.
func (r *Room) setTimer(d time.Duration, fn func()) {
	r.stopTimer()
	r.timerID++
	r.timer = &countdown{id: r.timerID, full: d, rest: d, fn: fn}
	r.runTimer()
}

func (r *Room) stopTimer() {
	r.holdTimer()
	r.timer = nil
}

// runTimer lets the timer go on from what is left of it.
func (r *Room) runTimer() {
	t := r.timer
	if t == nil || r.paused || r.closed {
		return
	}
	t.until = time.Now().Add(t.rest)
	if t.fn == nil {
		return
	}
	gen := r.gen
	t.clock = time.AfterFunc(t.rest, r.timerFunc(
		func() bool { return r.gen == gen },
		func() {
			r.timer = nil
			t.fn()
		},
	))
}

// holdTimer stops the timer, keeping what is left. A timer that has fired but
// is still waiting for the lock is stopped too: gen no longer matches.
func (r *Room) holdTimer() {
	r.gen++
	t := r.timer
	if t == nil || t.until.IsZero() {
		return
	}
	if t.clock != nil {
		t.clock.Stop()
	}
	t.rest = t.left()
	t.until = time.Time{}
}

// left is how much of the timer there is still to go.
func (t *countdown) left() time.Duration {
	if t.until.IsZero() {
		return t.rest
	}
	return max(0, time.Until(t.until))
}

// ---- управление ведущим ----

// worksOnPause: everything else moves the game on, whoever does it, and waits
// until the showman resumes it.
func worksOnPause(t entity.ActionType) bool {
	switch t { //nolint:exhaustive // остальные действия двигают игру и ждут конца паузы
	case entity.ActionChat, entity.ActionSeat, entity.ActionSetScore, entity.ActionFreeSeat,
		entity.ActionPause, entity.ActionResume, entity.ActionAddTime, entity.ActionReady, entity.ActionVoteShowman:
		return true
	default:
		return false
	}
}

func (r *Room) onPause(entity.Action) error {
	if r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) {
		return errWrongPhase
	}
	if r.paused {
		return nil
	}
	r.hold()
	r.systemf("Ведущий ставит игру на паузу")
	return nil
}

// hold puts the game on pause, if there is one to pause.
func (r *Room) hold() {
	if r.paused || r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) {
		return
	}
	r.holdTimer()
	r.paused = true
	r.pausedAt = time.Now()
}

func (r *Room) onResume(entity.Action) error {
	if !r.paused {
		return nil
	}
	r.paused = false
	for i := range r.seats { // a false start is not waited out during a pause
		if s := &r.seats[i]; s.blockedUntil.After(r.pausedAt) {
			s.blockedUntil = s.blockedUntil.Add(time.Since(r.pausedAt))
		}
	}
	r.runTimer()
	r.systemf("Игра продолжается")
	return nil
}

// onAddTime extends the timer the showman saw. If it has ended by now, the
// next one is not the one they meant.
func (r *Room) onAddTime(a entity.Action) error {
	t := r.timer
	switch {
	case t == nil || t.id != a.Timer:
		return errTimerGone
	case !t.extendable():
		return errTimeAddedMax
	}
	r.holdTimer()
	t.added += addTimeStep
	t.rest += addTimeStep
	t.full = max(t.full, t.rest)
	r.runTimer()
	return nil
}

// extendable: the wait for media is never longer than maxLoading.
func (t *countdown) extendable() bool { return t.load == nil && t.added+addTimeStep <= maxAddTime }

// timerView fills in the part of the View about the clock.
func (r *Room) timerView(v *View) {
	v.Paused = r.paused
	t := r.timer
	if t == nil {
		return
	}
	v.TimerID = t.id
	if t.load != nil {
		return // the clock of the question has not started, there is none to show
	}
	v.TimerManual = t.fn == nil
	v.CanAddTime = t.extendable()
	v.DeadlineDur = t.full.Milliseconds()
	if t.until.IsZero() {
		v.TimeLeft = t.rest.Milliseconds()
	} else {
		v.Deadline = t.until.UnixMilli()
	}
}
