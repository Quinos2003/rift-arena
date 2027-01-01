package domain

import "testing"

// Values computed independently with a Python port of the same PCG step,
// so a change to the constants or the output permutation is caught even if
// the client mirror changes the same way.
func TestRNGGolden(t *testing.T) {
	r := NewRNG(42)
	want := []uint32{1971522493, 242089394, 3457789919, 3637502659, 19596830}
	for i, w := range want {
		if got := r.Uint32(); got != w {
			t.Fatalf("value %d: got %d, want %d", i, got, w)
		}
	}
}

func TestIntnRange(t *testing.T) {
	r := NewRNG(7)
	for i := 0; i < 1000; i++ {
		if v := r.Intn(5); v < 0 || v >= 5 {
			t.Fatalf("Intn(5) = %d", v)
		}
	}
	if r.Intn(0) != 0 || r.Intn(-3) != 0 {
		t.Fatal("Intn of a non-positive bound should return 0, not panic")
	}
}
