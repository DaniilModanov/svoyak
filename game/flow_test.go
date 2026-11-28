package game

import (
	"math"
	"slices"
	"testing"

	"svoyak/siq"
)

func TestNumberOptions(t *testing.T) {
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
		{"overflow does not add wrapped values", math.MaxInt - 10, math.MaxInt, math.MaxInt, []int{math.MaxInt - 10, math.MaxInt}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := numberOptions(tt.min, tt.max, tt.step)
			if !slices.Equal(got, tt.want) {
				t.Errorf("numberOptions(%d, %d, %d) = %v, want %v", tt.min, tt.max, tt.step, got, tt.want)
			}
		})
	}
}

func TestNumberOptionsCapped(t *testing.T) {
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
	q := siq.Question{
		Price: 100,
		Type:  siq.QSecret,
		Params: []siq.Param{
			{Name: "question", Items: []siq.Item{{Value: "?"}}},
			{Name: "price", Type: "numberSet", NumberSet: &siq.NumberSet{Minimum: 500, Maximum: 100, Step: 100}},
		},
		Right: []string{"!"},
	}
	pkg := &siq.Package{Rounds: []siq.Round{{Name: "r", Themes: []siq.Theme{{Name: "t", Questions: []siq.Question{q}}}}}}
	r := NewRoom("test", "", &Pack{ID: "t", Archive: &siq.Archive{Package: pkg}}, 2, DefaultConfig())
	defer r.Close()

	host, _ := r.Join("Ведущий", RoleShowman, "")
	if _, err := r.Join("Аня", RolePlayer, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Join("Боря", RolePlayer, ""); err != nil {
		t.Fatal(err)
	}
	do := func(a Action) {
		t.Helper()
		if err := r.Do(host, a); err != nil {
			t.Fatalf("%s: %v", a.Type, err)
		}
	}
	do(Action{Type: "start"})
	do(Action{Type: "next"})
	do(Action{Type: "pick", Theme: 0, Question: 0})

	r.mu.Lock()
	phase := r.phase
	var to int
	if r.sec != nil && len(r.sec.candidates) > 0 {
		to = r.sec.candidates[0]
	}
	r.mu.Unlock()
	if phase == PhaseSecretTransfer {
		do(Action{Type: "transfer", Seat: to})
	}

	r.mu.Lock()
	phase, options := r.phase, slices.Clone(r.sec.options)
	r.mu.Unlock()
	if phase != PhaseSecretPrice {
		t.Fatalf("phase = %q, want %q", phase, PhaseSecretPrice)
	}
	if want := []int{100, 200, 300, 400, 500}; !slices.Equal(options, want) {
		t.Fatalf("options = %v, want %v", options, want)
	}
	do(Action{Type: "secretPrice", Amount: 300})

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase != PhaseQuestion || r.cur.price != 300 {
		t.Errorf("phase = %q, price = %d; want question at 300", r.phase, r.cur.price)
	}
}
