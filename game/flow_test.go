package game

import (
	"math"
	"slices"
	"testing"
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
		{"overflow does not loop", math.MaxInt - 10, math.MaxInt, math.MaxInt, []int{math.MaxInt - 10, math.MaxInt}},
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
	if len(got) != 51 {
		t.Fatalf("len = %d, want 51 (50 steps + max)", len(got))
	}
	if got[len(got)-1] != 1_000_000 {
		t.Errorf("last = %d, want max", got[len(got)-1])
	}
}
