package domain

import "testing"

func twoPlayerRoster() []RosterEntry {
	return []RosterEntry{{ID: 1, Team: TeamA, Name: "a"}, {ID: 2, Team: TeamB, Name: "b"}}
}

func randomInputs(rng *RNG, ids []uint16, seq map[uint16]uint32, tick uint32) []PlayerInputs {
	var out []PlayerInputs
	for _, id := range ids {
		if rng.Intn(10) == 0 {
			continue // simulate a missing input this tick
		}
		n := 1 + rng.Intn(2)
		pi := PlayerInputs{ID: id}
		for k := 0; k < n; k++ {
			seq[id]++
			pi.Inputs = append(pi.Inputs, Input{
				Seq:      seq[id],
				Buttons:  uint8(rng.Intn(32)),
				Aim:      uint16(rng.Uint32()),
				ViewTick: tick - uint32(rng.Intn(8)),
				ViewFrac: uint8(rng.Intn(256)),
			})
		}
		out = append(out, pi)
	}
	return out
}

func TestStepIsDeterministic(t *testing.T) {
	roster := []RosterEntry{{1, TeamA, "a"}, {2, TeamA, "b"}, {3, TeamB, "c"}, {4, TeamB, "d"}}
	ids := []uint16{1, 2, 3, 4}
	run := func() []uint64 {
		w := NewWorld(DefaultArena(), roster, 7)
		rng := NewRNG(99)
		seq := map[uint16]uint32{}
		var hashes []uint64
		for i := 0; i < 3000 && !w.Over; i++ {
			w.Step(randomInputs(rng, ids, seq, w.Tick))
			hashes = append(hashes, w.Hash())
		}
		return hashes
	}
	a, b := run(), run()
	if len(a) != len(b) {
		t.Fatalf("length differs: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("diverged at tick %d", i+1)
		}
	}
}

func TestInputOrderInSliceDoesNotMatter(t *testing.T) {
	in1 := PlayerInputs{ID: 1, Inputs: []Input{{Seq: 1, Buttons: BtnRight}}}
	in2 := PlayerInputs{ID: 2, Inputs: []Input{{Seq: 1, Buttons: BtnLeft}}}
	w1 := NewWorld(DefaultArena(), twoPlayerRoster(), 1)
	w2 := NewWorld(DefaultArena(), twoPlayerRoster(), 1)
	w1.Step([]PlayerInputs{in1, in2})
	w2.Step([]PlayerInputs{in2, in1})
	if w1.Hash() != w2.Hash() {
		t.Fatal("input slice order changed the result")
	}
}

func openArena() *Arena {
	return &Arena{
		ID: "open", Width: px(2000), Height: px(1200),
		Spawns: [2][]Vec{{{X: px(100), Y: px(600)}}, {{X: px(700), Y: px(600)}}},
	}
}

func TestKillScoresAndRespawns(t *testing.T) {
	w := NewWorld(openArena(), twoPlayerRoster(), 3)
	var seq uint32
	shots := 0
	for w.Player(2).Alive {
		seq++
		w.Step([]PlayerInputs{{ID: 1, Inputs: []Input{{Seq: seq, Buttons: BtnFire, Aim: 0, ViewTick: w.Tick}}}})
		for _, e := range w.Events {
			if e.Kind == EvShot && e.B == 2 {
				shots++
			}
		}
		if w.Tick > 200 {
			t.Fatal("target never died")
		}
	}
	if shots != MaxHP/ShotDamage {
		t.Fatalf("want %d hits to kill, got %d", MaxHP/ShotDamage, shots)
	}
	if w.Score[TeamA] != 1 || w.Player(1).Kills != 1 || w.Player(2).Deaths != 1 {
		t.Fatalf("score not updated: %+v", w.Score)
	}
	died := w.Tick
	for w.Tick < died+RespawnTicks {
		w.Step(nil)
	}
	if !w.Player(2).Alive || w.Player(2).HP != MaxHP {
		t.Fatal("did not respawn")
	}
}

func TestFireCooldown(t *testing.T) {
	w := NewWorld(openArena(), twoPlayerRoster(), 3)
	fired := 0
	for i := uint32(1); i <= FireCooldown*3; i++ {
		w.Step([]PlayerInputs{{ID: 1, Inputs: []Input{{Seq: i, Buttons: BtnFire, ViewTick: w.Tick}}}})
		for _, e := range w.Events {
			if e.Kind == EvShot {
				fired++
			}
		}
	}
	if fired != 3 {
		t.Fatalf("want 3 shots in %d ticks, got %d", FireCooldown*3, fired)
	}
}

func TestMatchEndsOnClock(t *testing.T) {
	w := NewWorld(openArena(), twoPlayerRoster(), 3)
	for !w.Over {
		w.Step(nil)
	}
	if w.Tick != MatchTicks || w.Winner != -1 {
		t.Fatalf("tick %d winner %d", w.Tick, w.Winner)
	}
}
