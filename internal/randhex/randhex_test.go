package randhex

import (
	"encoding/hex"
	"testing"
)

func TestString(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 4, 16} {
		s := String(n)
		if len(s) != 2*n {
			t.Fatalf("String(%d) = %q: want %d chars", n, s, 2*n)
		}
		if _, err := hex.DecodeString(s); err != nil {
			t.Fatalf("String(%d) = %q: %v", n, s, err)
		}
	}
	first, second := String(16), String(16)
	if first == second {
		t.Fatal("two 128-bit values are equal")
	}
}
