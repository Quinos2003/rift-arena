package domain

import "testing"

// duel puts player 2 dist px straight right of player 1 in the open arena
// and lets the lag-compensation history record the layout.
func duel(t *testing.T, dist int32) *World {
	t.Helper()
	w := NewWorld(openArena(), twoPlayerRoster(), 3)
	a := w.Player(1)
	a.Pos = Vec{X: 400 * SubPx, Y: 600 * SubPx}
	w.Player(2).Pos = Vec{X: a.Pos.X + dist*SubPx, Y: a.Pos.Y}
	w.Step(nil)
	w.Step(nil)
	return w
}

// volley fires once with buttons on top of BtnFire and returns damage dealt
// to player 2 and the number of shot events.
func volley(w *World, seq uint32, buttons uint8) (dmg int32, shots int) {
	before := w.Player(2).HP
	w.Step([]PlayerInputs{{ID: 1, Inputs: []Input{{Seq: seq, Buttons: BtnFire | buttons, ViewTick: w.Tick}}}})
	for _, e := range w.Events {
		if e.Kind == EvShot {
			shots++
		}
	}
	return before - w.Player(2).HP, shots
}

func TestWeaponSwitchDelaysFire(t *testing.T) {
	w := duel(t, 100)
	if _, shots := volley(w, 1, BtnSelect(WeaponLance)); shots != 0 {
		t.Fatalf("fired %d shots on the switch tick", shots)
	}
	if w.Player(1).Weapon != WeaponLance {
		t.Fatalf("weapon %d", w.Player(1).Weapon)
	}
	seq := uint32(1)
	for w.Tick < SwitchDelay+2 {
		seq++
		if _, shots := volley(w, seq, 0); shots != 0 {
			t.Fatalf("fired during switch delay at tick %d", w.Tick)
		}
	}
	seq++
	if dmg, _ := volley(w, seq, 0); dmg != Weapons[WeaponLance].Damage {
		t.Fatalf("lance dealt %d", dmg)
	}
	// Re-selecting the held weapon is not a switch and adds no delay.
	gap := uint32(0)
	for shots := 0; shots == 0; gap++ {
		seq++
		_, shots = volley(w, seq, BtnSelect(WeaponLance))
		if gap > Weapons[WeaponLance].Cooldown {
			t.Fatalf("re-selecting the held weapon blocked fire")
		}
	}
	if gap != Weapons[WeaponLance].Cooldown {
		t.Fatalf("next lance shot after %d ticks, want %d", gap, Weapons[WeaponLance].Cooldown)
	}
}

func TestScattergunFalloffByRange(t *testing.T) {
	sg := Weapons[WeaponScattergun]
	cases := []struct {
		dist      int32
		wantShots int
		minHits   int32
		maxHits   int32
	}{
		{60, sg.Pellets, int32(sg.Pellets), int32(sg.Pellets)}, // point blank: every pellet lands
		{300, sg.Pellets, 1, int32(sg.Pellets) - 1},            // spread opens up
		{500, sg.Pellets, 0, 0},                                // beyond range
	}
	for _, c := range cases {
		w := duel(t, c.dist)
		volley(w, 1, BtnSelect(WeaponScattergun))
		for w.Tick < SwitchDelay+3 {
			w.Step(nil)
		}
		dmg, shots := volley(w, 2, 0)
		if shots != c.wantShots {
			t.Fatalf("dist %d: %d shot events, want %d", c.dist, shots, c.wantShots)
		}
		hits := dmg / sg.Damage
		if dmg%sg.Damage != 0 || hits < c.minHits || hits > c.maxHits {
			t.Fatalf("dist %d: %d damage (%d hits), want %d..%d hits", c.dist, dmg, hits, c.minHits, c.maxHits)
		}
	}
}

func TestWeaponRanges(t *testing.T) {
	for id, wp := range Weapons {
		for _, inRange := range []bool{true, false} {
			dist := wp.Range/SubPx - 40
			if !inRange {
				dist = wp.Range/SubPx + 40
			}
			w := duel(t, dist)
			if id != int(WeaponRifle) {
				volley(w, 1, BtnSelect(uint8(id)))
				for w.Tick < SwitchDelay+3 {
					w.Step(nil)
				}
			}
			dmg, _ := volley(w, 2, 0)
			if got := dmg > 0; got != inRange {
				t.Fatalf("%s at %d px: damage %d", wp.Name, dist, dmg)
			}
		}
	}
}

func TestEachWeaponCooldown(t *testing.T) {
	for id, wp := range Weapons {
		w := duel(t, 2000) // out of range of everything: count shots only
		volley(w, 1, BtnSelect(uint8(id)))
		for w.Tick < SwitchDelay+3 {
			w.Step(nil)
		}
		shots := 0
		for i := uint32(0); i < wp.Cooldown*3; i++ {
			_, s := volley(w, 2+i, 0)
			shots += s
		}
		if want := 3 * wp.Pellets; shots != want {
			t.Fatalf("%s: %d shot events in %d ticks, want %d", wp.Name, shots, wp.Cooldown*3, want)
		}
	}
}

func TestWeaponIsInSnapshotAndHash(t *testing.T) {
	w := duel(t, 2000)
	before := w.Hash()
	w.Player(1).Weapon = WeaponScattergun // nothing else differs
	if w.Hash() == before {
		t.Fatal("weapon does not affect the state hash")
	}
	e := w.Snapshot().Entity(1)
	if got := (e.Flags & FlagWeaponMask) >> FlagWeaponShift; got != WeaponScattergun {
		t.Fatalf("snapshot weapon %d", got)
	}
}
