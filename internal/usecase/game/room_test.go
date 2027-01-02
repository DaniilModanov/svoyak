package game

import (
	"errors"
	"testing"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/siq"
)

func testRoom(rounds ...entity.Round) *Room {
	pkg := &entity.Package{Name: "test", Rounds: rounds}
	return NewRoom(pkg.Name, "", &Pack{ID: pkg.Name, Archive: &siq.Archive{Package: pkg}}, 3, entity.DefaultConfig())
}

func TestJoinPassword(t *testing.T) {
	t.Parallel()
	pack := &Pack{Archive: &siq.Archive{Package: &entity.Package{}}}
	const right = "тайна"
	for _, c := range []struct {
		room, given string
		ok          bool
	}{
		{"", "", true},
		{"", "что угодно", true},
		{right, right, true},
		{right, "", false},
		{right, "тайнa", false}, // latin "a"
		{right, right + " ", false},
		{right, "тай", false},
	} {
		r := NewRoom("", c.room, pack, 3, entity.DefaultConfig())
		if r.HasPassword() != (c.room != "") {
			t.Errorf("room password %q: HasPassword = %v", c.room, r.HasPassword())
		}
		_, err := r.Join("Игрок", entity.RolePlayer, c.given)
		if c.ok && err != nil || !c.ok && !errors.Is(err, ErrPassword) {
			t.Errorf("room password %q, given %q: err = %v", c.room, c.given, err)
		}
	}
}

func TestTimerPanicDoesNotCrash(t *testing.T) {
	t.Parallel()
	r := testRoom()
	fired := make(chan struct{})

	r.mu.Lock()
	r.phase = entity.PhaseRoundIntro
	r.setTimer(time.Millisecond, func() {
		close(fired)
		panic("boom")
	})
	r.mu.Unlock()

	<-fired
	// The mutex must be released and the room ended, not left half-updated.
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		phase := r.phase
		r.mu.Unlock()
		if phase == entity.PhaseGameOver {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("phase = %q, want %q", phase, entity.PhaseGameOver)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartFinalQuestionWithoutQuestions(t *testing.T) {
	t.Parallel()
	r := testRoom(entity.Round{Name: finalName, Type: entity.RoundFinal, Themes: []entity.Theme{{Name: "пустая"}}})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roundIdx = 0

	for _, theme := range []int{-1, 0, 5} {
		r.phase = entity.PhaseFinalStake
		r.fin = &final{theme: theme, removed: map[int]bool{}}
		r.startFinalQuestion() // must not panic
		if r.phase != entity.PhaseGameOver {
			t.Errorf("theme %d: phase = %q, want %q", theme, r.phase, entity.PhaseGameOver)
		}
	}
}
