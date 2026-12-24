package domain

import "math"

// AimDir converts a quantised aim angle (0..65535 = 0..2pi) to a unit vector.
func AimDir(aim uint16) (float64, float64) {
	a := float64(aim) * (2 * math.Pi / 65536)
	return math.Cos(a), math.Sin(a)
}

// AimFromAngle quantises an angle in radians.
func AimFromAngle(rad float64) uint16 {
	turns := rad / (2 * math.Pi)
	turns -= math.Floor(turns)
	return uint16(int64(math.Round(turns*65536)) & 0xffff)
}

// rayCircle returns the distance along a unit ray to the first intersection
// with a circle, if any, ignoring hits behind the origin.
func rayCircle(ox, oy, dx, dy, cx, cy, r float64) (float64, bool) {
	fx, fy := ox-cx, oy-cy
	b := fx*dx + fy*dy
	c := fx*fx + fy*fy - r*r
	disc := b*b - c
	if disc < 0 {
		return 0, false
	}
	s := math.Sqrt(disc)
	t := -b - s
	if t < 0 {
		t = -b + s
	}
	if t < 0 {
		return 0, false
	}
	return t, true
}

// rayRect returns the entry distance of a unit ray into an AABB (slab test).
func rayRect(ox, oy, dx, dy float64, r Rect) (float64, bool) {
	tmin, tmax := math.Inf(-1), math.Inf(1)
	slab := func(o, d, lo, hi float64) bool {
		if d == 0 {
			return o >= lo && o <= hi
		}
		t1, t2 := (lo-o)/d, (hi-o)/d
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		tmin = math.Max(tmin, t1)
		tmax = math.Min(tmax, t2)
		return tmin <= tmax
	}
	if !slab(ox, dx, float64(r.X), float64(r.X+r.W)) || !slab(oy, dy, float64(r.Y), float64(r.Y+r.H)) {
		return 0, false
	}
	if tmax < 0 {
		return 0, false
	}
	if tmin < 0 {
		return 0, true
	}
	return tmin, true
}

// ShotResult is the outcome of one hitscan trace.
type ShotResult struct {
	End    Vec
	Victim int // index into players, -1 if none
}

// TraceShot casts a ray from origin along aim against walls and the given
// (possibly rewound) target positions. skip[i] excludes target i (shooter,
// teammates, dead players).
func TraceShot(a *Arena, origin Vec, aim uint16, targets []Vec, skip []bool) ShotResult {
	return TraceShotRange(a, origin, aim, ShotRange, targets, skip)
}

// TraceShotRange is TraceShot with an explicit maximum range.
func TraceShotRange(a *Arena, origin Vec, aim uint16, maxRange int32, targets []Vec, skip []bool) ShotResult {
	dx, dy := AimDir(aim)
	ox, oy := float64(origin.X), float64(origin.Y)
	best := float64(maxRange)
	victim := -1
	for _, w := range a.Walls {
		if t, ok := rayRect(ox, oy, dx, dy, w); ok && t < best {
			best = t
		}
	}
	for i, p := range targets {
		if skip[i] {
			continue
		}
		if t, ok := rayCircle(ox, oy, dx, dy, float64(p.X), float64(p.Y), PlayerRadius); ok && t < best {
			best, victim = t, i
		}
	}
	end := Vec{X: int32(math.Round(ox + dx*best)), Y: int32(math.Round(oy + dy*best))}
	return ShotResult{End: end, Victim: victim}
}
