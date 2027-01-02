package game

import (
	"errors"
	"fmt"
	"time"
)

// This file is about the clock: how long the phases of a room last, the one
// timer that moves the game on by itself, and how the showman holds it.

var (
	errPaused       = errors.New("Игра на паузе")
	errStopping     = errors.New("Сервер останавливается")
	errTimerGone    = errors.New("Этот таймер уже закончился")
	errTimeAddedMax = errors.New("Больше времени к этому таймеру не добавить — поставьте паузу")
	errTimerPreset  = errors.New("Неизвестный набор таймеров")
	errTimerCustom  = errors.New("Укажите свои значения таймеров")
	errTimerRange   = errors.New("Недопустимое время")
)

const (
	addTimeStep = 10 * time.Second
	maxAddTime  = 2 * time.Minute // к одному таймеру за всё время
)

// ---- настройка при создании комнаты ----

// timerField связывает одну настройку с её значением в Config. Числа — секунды.
type timerField struct {
	label      string
	value      func(*TimerValues) *int
	time       func(*Config) *time.Duration
	fast, slow int
	low, high  int
}

func timerFields() []timerField {
	return []timerField{
		{
			label: "время на кнопку", fast: 3, slow: 8, low: 2, high: 60,
			value: func(v *TimerValues) *int { return &v.Button },
			time:  func(c *Config) *time.Duration { return &c.ButtonTime },
		},
		{
			label: "устный ответ", fast: 12, slow: 35, low: 5, high: 300,
			value: func(v *TimerValues) *int { return &v.Answer },
			time:  func(c *Config) *time.Duration { return &c.AnswerTime },
		},
		{
			label: "показ правильного ответа", fast: 4, slow: 8, low: 2, high: 60,
			value: func(v *TimerValues) *int { return &v.AnswerShow },
			time:  func(c *Config) *time.Duration { return &c.AnswerShowTime },
		},
		{
			label: "письменный ответ", fast: 20, slow: 60, low: 10, high: 600,
			value: func(v *TimerValues) *int { return &v.Written },
			time:  func(c *Config) *time.Duration { return &c.WrittenTime },
		},
		{
			label: "ставка в финале", fast: 20, slow: 45, low: 10, high: 300,
			value: func(v *TimerValues) *int { return &v.FinalStake },
			time:  func(c *Config) *time.Duration { return &c.FinalStakeTime },
		},
		{
			label: "ответ в финале", fast: 30, slow: 90, low: 10, high: 600,
			value: func(v *TimerValues) *int { return &v.Final },
			time:  func(c *Config) *time.Duration { return &c.FinalTime },
		},
	}
}

// TimerOptions — что предложить при создании комнаты. «Обычно» — сами cfg.
func (cfg Config) TimerOptions() TimerOptions {
	fast := TimerPresetView{Preset: TimersFast}
	normal := TimerPresetView{Preset: TimersNormal}
	slow := TimerPresetView{Preset: TimersSlow}
	var o TimerOptions
	for _, f := range timerFields() {
		*f.value(&fast.Values) = f.fast
		*f.value(&normal.Values) = int(*f.time(&cfg) / time.Second)
		*f.value(&slow.Values) = f.slow
		*f.value(&o.Min) = f.low
		*f.value(&o.Max) = f.high
	}
	o.Presets = []TimerPresetView{fast, normal, slow}
	return o
}

// WithTimers применяет настройки комнаты к таймингам сервера. Без настроек
// тайминги остаются прежними.
func (cfg Config) WithTimers(s *TimerSettings) (Config, error) {
	if s == nil {
		return cfg, nil
	}
	cfg.ManualAnswer = s.ManualAnswer
	if s.Preset == TimersCustom && s.Custom == nil {
		return cfg, errTimerCustom
	}
	for _, f := range timerFields() {
		var seconds int
		switch s.Preset {
		case TimersNormal:
			continue
		case TimersFast:
			seconds = f.fast
		case TimersSlow:
			seconds = f.slow
		case TimersCustom:
			seconds = *f.value(s.Custom)
			if seconds < f.low || seconds > f.high {
				return cfg, fmt.Errorf("%w: %s — от %d до %d с", errTimerRange, f.label, f.low, f.high)
			}
		default:
			return cfg, errTimerPreset
		}
		*f.time(&cfg) = time.Duration(seconds) * time.Second
	}
	return cfg, nil
}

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
func worksOnPause(t ActionType) bool {
	switch t { //nolint:exhaustive // остальные действия двигают игру и ждут конца паузы
	case ActionChat, ActionSeat, ActionSetScore, ActionFreeSeat, ActionPause, ActionResume, ActionAddTime, ActionReady,
		ActionVoteShowman:
		return true
	default:
		return false
	}
}

func (r *Room) onPause(Action) error {
	if r.inPhase(PhaseLobby, PhaseGameOver) {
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
	if r.paused || r.inPhase(PhaseLobby, PhaseGameOver) {
		return
	}
	r.holdTimer()
	r.paused = true
	r.pausedAt = time.Now()
}

func (r *Room) onResume(Action) error {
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
func (r *Room) onAddTime(a Action) error {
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
