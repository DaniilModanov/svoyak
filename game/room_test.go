package game

import (
	"testing"
	"time"

	"svoyak/siq"
)

func testRoom(rounds ...siq.Round) *Room {
	pkg := &siq.Package{Name: "test", Rounds: rounds}
	return NewRoom(pkg.Name, "", &Pack{ID: pkg.Name, Archive: &siq.Archive{Package: pkg}}, 3, DefaultConfig())
}

func TestTimerPanicDoesNotCrash(t *testing.T) {
	t.Parallel()
	r := testRoom()
	fired := make(chan struct{})

	r.mu.Lock()
	r.phase = PhaseRoundIntro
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
		if phase == PhaseGameOver {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("phase = %q, want %q", phase, PhaseGameOver)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartFinalQuestionWithoutQuestions(t *testing.T) {
	t.Parallel()
	r := testRoom(siq.Round{Name: "Финал", Type: siq.RoundFinal, Themes: []siq.Theme{{Name: "пустая"}}})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roundIdx = 0

	for _, theme := range []int{-1, 0, 5} {
		r.phase = PhaseFinalStake
		r.fin = &final{theme: theme, removed: map[int]bool{}}
		r.startFinalQuestion() // must not panic
		if r.phase != PhaseGameOver {
			t.Errorf("theme %d: phase = %q, want %q", theme, r.phase, PhaseGameOver)
		}
	}
}
