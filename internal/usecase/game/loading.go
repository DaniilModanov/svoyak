package game

import (
	"errors"
	"slices"
	"strings"
	"time"

	"svoyak/internal/entity"
)

// This file decides when the clock of a question starts. Pictures, sound and
// video take time to load, so the clock waits until everybody at the table who
// is online has them, but no longer than maxLoading.
//
// The wait is the timer of the phase: whatever replaces or stops that timer
// ends the wait too, a pause holds it, and its id tells one wait from another.

var (
	errLoaded  = errors.New("Вопрос уже начался")
	errLoading = errors.New("Вопрос ещё загружается")
)

const (
	maxLoading = 15 * time.Second
	// refreshGrace is how long the wait holds for someone whose connection
	// dropped. A page that does not show the picture gets refreshed, and the
	// clock must not start in that very second.
	refreshGrace = 3 * time.Second
)

// loading is set on a timer that waits for media.
type loading struct {
	ready map[string]bool // client IDs; what they say only ever shortens the wait
}

// loading is the wait going on now, or nil.
func (r *Room) loading() *loading {
	if r.timer == nil {
		return nil
	}
	return r.timer.load
}

// startWhenLoaded starts the clock of the phase, after everybody has loaded
// content. Without media in it the clock starts at once.
func (r *Room) startWhenLoaded(content []Content) {
	if !slices.ContainsFunc(content, func(c Content) bool { return isMedia(c) && c.URL != "" }) {
		r.startClock()
		return
	}
	l := &loading{ready: map[string]bool{}}
	r.setTimer(maxLoading, r.loadTimeUp(l))
	r.timer.load = l
}

// isMedia: HTML is not waited for, a browser does not tell if a frame has loaded.
func isMedia(c Content) bool {
	return c.Kind == entity.ItemImage || c.Kind == entity.ItemAudio || c.Kind == entity.ItemVideo
}

// startClock starts the clock that the wait, if there was one, held up.
func (r *Room) startClock() {
	switch r.phase { //nolint:exhaustive // медиа есть только в этих фазах
	case entity.PhaseQuestion:
		r.setTimer(readingTime(r.cur.question.Body()), r.readingDone)
	case entity.PhaseWritten:
		answerTime := r.cfg.WrittenTime
		if r.wr.final {
			answerTime = r.cfg.FinalTime
		}
		r.setTimer(readingTime(r.cur.question.Body())+answerTime, r.endWritten)
	case entity.PhaseAnswer:
		d := r.cfg.AnswerShowTime
		if len(r.cur.answerContent) > 0 {
			d += 3 * time.Second
		}
		r.setTimer(d, r.afterAnswer)
	}
}

func (r *Room) loadTimeUp(l *loading) func() {
	return func() {
		if late := r.waitingFor(l); len(late) > 0 && r.phase != entity.PhaseAnswer {
			r.systemf("Начинаем, хотя вопрос загрузился не у всех: %s", strings.Join(late, ", "))
		}
		r.startClock()
	}
}

// checkLoaded ends the wait once there is nobody left to wait for. It runs
// after everything that changes the state: people leave, join and change places.
func (r *Room) checkLoaded() {
	if l := r.loading(); l != nil && !r.paused && len(r.waitingFor(l)) == 0 {
		r.startClock()
	}
}

// waitingFor names those who hold up the clock.
func (r *Room) waitingFor(l *loading) []string {
	var out []string
	for _, id := range append([]string{r.showmanID}, r.seatedIDs()...) {
		if c := r.clients[id]; c != nil && !l.ready[id] && (c.conns > 0 || time.Since(c.lostAt) < refreshGrace) {
			out = append(out, c.Name)
		}
	}
	return out
}

func (r *Room) seatedIDs() []string {
	out := make([]string, 0, len(r.seats))
	for _, s := range r.seats {
		out = append(out, s.clientID)
	}
	return out
}

// lost notes that the participant has no connections left. Whatever page comes
// back instead will have to load the media anew.
func (r *Room) lost(c *Client) {
	c.lostAt = time.Now()
	l := r.loading()
	if l == nil {
		return
	}
	delete(l.ready, c.ID)
	time.AfterFunc(refreshGrace, r.timerFunc(
		func() bool { return r.loading() == l },
		func() {}, // timerFunc checks the wait afterwards
	))
}

// onReady takes the word of a client that it has loaded the media of the wait
// it names. Only those at the table are waited for, so only they have a say.
func (r *Room) onReady(by actor, a entity.Action) error {
	l := r.loading()
	if l == nil || r.timer.id != a.Timer || l.ready[by.client.ID] || (by.seat < 0 && !by.showman) {
		return errLoaded
	}
	l.ready[by.client.ID] = true
	return nil
}

// onBegin: the showman does not want to wait any longer. The button names the
// wait it was shown for: a late press must not hurry the question itself.
func (r *Room) onBegin(a entity.Action) error {
	if r.loading() == nil || r.timer.id != a.Timer {
		return errLoaded
	}
	r.systemf("Ведущий начинает, не дожидаясь загрузки")
	r.startClock()
	return nil
}

func (r *Room) loadingView(who viewer) *LoadingView {
	l := r.loading()
	if l == nil {
		return nil
	}
	return &LoadingView{
		Needed:  (who.showman || who.seat >= 0) && !l.ready[who.client.ID],
		Waiting: nonNil(r.waitingFor(l)),
	}
}
