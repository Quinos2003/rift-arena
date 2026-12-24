package lobby

import (
	"testing"
	"time"
)

func TestArenaRotation(t *testing.T) {
	var got []string
	for n := 1; n <= 4; n++ {
		got = append(got, arenaFor(RotateArenas, n))
	}
	want := []string{"foundry", "canyon", "twin-gates", "foundry"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rotation %v want %v", got, want)
		}
	}
	if arenaFor("open", 7) != "open" {
		t.Fatal("a fixed arena must not rotate")
	}
}

func TestLockoutDoublesAndCaps(t *testing.T) {
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, w := range want {
		if got := lockout(i + 1); got != w {
			t.Fatalf("lockout(%d) = %v want %v", i+1, got, w)
		}
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{"": "player", "  kite  ": "kite", "a\x00b\x1b": "ab", "abcdefghijklmnopqrstuvwxyz": "abcdefghijklmnop"}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q want %q", in, got, want)
		}
	}
}
