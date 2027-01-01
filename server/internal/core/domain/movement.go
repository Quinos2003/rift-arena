package domain

// This file is mirrored line for line by client/src/sim.ts. Any change here
// must be made there too; the movement golden test guards the pair.

// circleHitsRect reports whether a circle of PlayerRadius at (cx, cy)
// overlaps r. Pure integer math.
func circleHitsRect(cx, cy int32, r Rect) bool {
	nx := clamp32(cx, r.X, r.X+r.W)
	ny := clamp32(cy, r.Y, r.Y+r.H)
	dx := int64(cx - nx)
	dy := int64(cy - ny)
	return dx*dx+dy*dy < int64(PlayerRadius)*int64(PlayerRadius)
}

// Blocked reports whether a player centred at (x, y) would overlap a wall.
func (a *Arena) Blocked(x, y int32) bool {
	for _, w := range a.Walls {
		if circleHitsRect(x, y, w) {
			return true
		}
	}
	return false
}

// moveAxis advances one coordinate by delta, halving the step until it fits.
// This lets a player slide flush against a wall instead of stopping short.
func (a *Arena) moveAxis(p Vec, delta int32, horizontal bool) Vec {
	step := delta
	for step != 0 {
		n := p
		if horizontal {
			n.X = clamp32(p.X+step, PlayerRadius, a.Width-PlayerRadius)
		} else {
			n.Y = clamp32(p.Y+step, PlayerRadius, a.Height-PlayerRadius)
		}
		if !a.Blocked(n.X, n.Y) {
			return n
		}
		step /= 2
	}
	return p
}

// Move applies one input's worth of movement to p and returns the new
// position. X is resolved before Y.
func (a *Arena) Move(p Vec, buttons uint8) Vec {
	var dx, dy int32
	if buttons&BtnLeft != 0 {
		dx--
	}
	if buttons&BtnRight != 0 {
		dx++
	}
	if buttons&BtnUp != 0 {
		dy--
	}
	if buttons&BtnDown != 0 {
		dy++
	}
	speed := int32(MoveSpeed)
	if dx != 0 && dy != 0 {
		speed = DiagSpeed
	}
	if dx != 0 {
		p = a.moveAxis(p, dx*speed, true)
	}
	if dy != 0 {
		p = a.moveAxis(p, dy*speed, false)
	}
	return p
}

func clamp32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
