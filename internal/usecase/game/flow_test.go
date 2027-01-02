package game

import (
	"math"
	"slices"
	"testing"

	"svoyak/internal/entity"
	"svoyak/internal/siq"
)

func TestNumberOptions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		min, max, step int
		want           []int
	}{
		{"regular", 100, 500, 100, []int{100, 200, 300, 400, 500}},
		{"step does not hit max", 100, 450, 100, []int{100, 200, 300, 400, 450}},
		{"zero step", 100, 500, 0, []int{100, 500}},
		{"negative step", 100, 500, -100, []int{100, 500}},
		{"min equals max", 300, 300, 100, []int{300}},
		{"min equals max, zero step", 300, 300, 0, []int{300}},
		{"min > max (SAN-16)", 500, 100, 100, []int{100, 200, 300, 400, 500}},
		{"min > max, zero step", 500, 100, 0, []int{100, 500}},
		{"step larger than range", 100, 200, 1000, []int{100, 200}},
		{
			"overflow does not add wrapped values",
			math.MaxInt - 10, math.MaxInt, math.MaxInt,
			[]int{math.MaxInt - 10, math.MaxInt},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := numberOptions(tt.min, tt.max, tt.step)
			if !slices.Equal(got, tt.want) {
				t.Errorf("numberOptions(%d, %d, %d) = %v, want %v", tt.min, tt.max, tt.step, got, tt.want)
			}
		})
	}
}

func TestNumberOptionsCapped(t *testing.T) {
	t.Parallel()
	got := numberOptions(1, 1_000_000, 1)
	if len(got) != maxNumberOptions {
		t.Fatalf("len = %d, want %d", len(got), maxNumberOptions)
	}
	if got[len(got)-1] != 1_000_000 {
		t.Errorf("last = %d, want max", got[len(got)-1])
	}
}

// TestSecretInvertedNumberSet plays a secret question whose numberSet has
// min > max end to end: pick → transfer → choose price. The package is built
// directly, bypassing siq.Parse normalization, so numberOptions is what keeps
// the game from crashing.
func TestSecretInvertedNumberSet(t *testing.T) {
	t.Parallel()
	q := question(100, entity.QSecret, numberSet(500, 100, 100))
	themes := []entity.Theme{{Name: "t", Questions: []entity.Question{q}}}
	pkg := &entity.Package{Rounds: []entity.Round{{Name: "r", Themes: themes}}}
	r := NewRoom("test", "", &Pack{ID: "t", Archive: &siq.Archive{Package: pkg}}, 2, entity.DefaultConfig())
	defer r.Close()

	host := join(t, r, "Ведущий", entity.RoleShowman)
	join(t, r, "Аня", entity.RolePlayer)
	join(t, r, "Боря", entity.RolePlayer)
	do := func(a entity.Action) {
		t.Helper()
		if err := r.Do(host, a); err != nil {
			t.Fatalf("%s: %v", a.Type, err)
		}
	}
	do(entity.Action{Type: entity.ActionStart})
	do(entity.Action{Type: entity.ActionNext})
	do(entity.Action{Type: entity.ActionPick, Theme: 0, Question: 0})

	r.mu.Lock()
	phase := r.phase
	var to int
	if r.sec != nil && len(r.sec.candidates) > 0 {
		to = r.sec.candidates[0]
	}
	r.mu.Unlock()
	if phase == entity.PhaseSecretTransfer {
		do(entity.Action{Type: entity.ActionTransfer, Seat: to})
	}

	r.mu.Lock()
	phase, options := r.phase, slices.Clone(r.sec.options)
	r.mu.Unlock()
	if phase != entity.PhaseSecretPrice {
		t.Fatalf("phase = %q, want %q", phase, entity.PhaseSecretPrice)
	}
	if want := []int{100, 200, 300, 400, 500}; !slices.Equal(options, want) {
		t.Fatalf("options = %v, want %v", options, want)
	}
	do(entity.Action{Type: entity.ActionSecretPrice, Amount: 300})

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase != entity.PhaseQuestion || r.cur.price != 300 {
		t.Errorf("phase = %q, price = %d; want question at 300", r.phase, r.cur.price)
	}
}
