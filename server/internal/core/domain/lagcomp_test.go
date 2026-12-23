package domain

import "testing"

// setupRewind puts a shooter at (100,600) aiming right and a target that
// starts on the firing line at x=700 and walks down 4 px per tick.
func setupRewind(t *testing.T, ticks int) (*World, uint32) {
	t.Helper()
	w := NewWorld(openArena(), twoPlayerRoster(), 1)
	var seq uint32
	for i := 0; i < ticks; i++ {
		seq++
		w.Step([]PlayerInputs{{ID: 2, Inputs: []Input{{Seq: seq, Buttons: BtnDown}}}})
	}
	return w, seq
}

func fireAt(w *World, viewTick uint32, frac uint8) Event {
	w.Step([]PlayerInputs{{ID: 1, Inputs: []Input{{Seq: 1, Buttons: BtnFire, Aim: 0, ViewTick: viewTick, ViewFrac: frac}}}})
	for _, e := range w.Events {
		if e.Kind == EvShot {
			return e
		}
	}
	return Event{}
}

func TestRewindHitsWhereShooterSawTarget(t *testing.T) {
	w, _ := setupRewind(t, 20) // target now 80 px below the line
	if got := fireAt(w, 2, 0); got.B != 2 {
		t.Fatalf("shot at view tick 2 should hit, event %+v", got)
	}
	if w.Player(2).HP != MaxHP-ShotDamage {
		t.Fatalf("damage not applied to present-time victim, hp %d", w.Player(2).HP)
	}
}

func TestNoRewindMissesMovedTarget(t *testing.T) {
	w, _ := setupRewind(t, 20)
	if got := fireAt(w, w.Tick, 0); got.B != 0 {
		t.Fatalf("shot at current view should miss, event %+v", got)
	}
}

func TestRewindIsCappedAtMaxRewind(t *testing.T) {
	w, _ := setupRewind(t, 60)
	// Claiming to see tick 1 must be clamped to now-1-30, where the target
	// was already ~120 px off the line.
	if got := fireAt(w, 1, 0); got.B != 0 {
		t.Fatalf("stale view time must be clamped, event %+v", got)
	}
}

func TestRewindInterpolatesBetweenTicks(t *testing.T) {
	w, _ := setupRewind(t, 20)
	// Target y at tick k is 600+4k px. Tick 5 -> 620 (edge of hit radius
	// along the centre line is <20), tick 4.5 -> 618: hit; tick 5.5 -> 622: miss.
	if got := fireAt(w, 4, 128); got.B != 2 {
		t.Fatalf("tick 4.5 should hit, event %+v", got)
	}
	w2, _ := setupRewind(t, 20)
	if got := fireAt(w2, 5, 128); got.B != 0 {
		t.Fatalf("tick 5.5 should miss, event %+v", got)
	}
}

func TestClampView(t *testing.T) {
	cases := []struct {
		now, view uint32
		frac      uint8
		wantT     uint32
		wantF     uint8
	}{
		{now: 100, view: 99, frac: 10, wantT: 99, wantF: 0},
		{now: 100, view: 500, frac: 10, wantT: 99, wantF: 0},
		{now: 100, view: 80, frac: 10, wantT: 80, wantF: 10},
		{now: 100, view: 10, frac: 10, wantT: 69, wantF: 0},
		{now: 5, view: 0, frac: 10, wantT: 0, wantF: 10},
	}
	for _, c := range cases {
		gt, gf := ClampView(c.now, c.view, c.frac)
		if gt != c.wantT || gf != c.wantF {
			t.Errorf("ClampView(%d,%d,%d) = %d,%d want %d,%d", c.now, c.view, c.frac, gt, gf, c.wantT, c.wantF)
		}
	}
}
