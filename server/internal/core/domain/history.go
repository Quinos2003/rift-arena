package domain

type histEntry struct {
	tick  uint32
	valid bool
	pos   []Vec
	alive []bool
}

// History is a ring of per-tick player positions used for lag compensation.
// Index i in pos/alive matches World.Players[i]; the roster is fixed for a
// match so indices stay stable.
type History struct {
	ring [HistoryTicks]histEntry
}

// Record stores the positions of all players at tick.
func (h *History) Record(tick uint32, players []*Player) {
	e := &h.ring[tick%HistoryTicks]
	e.tick, e.valid = tick, true
	e.pos = e.pos[:0]
	e.alive = e.alive[:0]
	for _, p := range players {
		e.pos = append(e.pos, p.Pos)
		e.alive = append(e.alive, p.Alive)
	}
}

func (h *History) at(tick uint32) *histEntry {
	e := &h.ring[tick%HistoryTicks]
	if !e.valid || e.tick != tick {
		return nil
	}
	return e
}

// ClampView limits a client's claimed view time to what the server will
// honour while processing tick now: no newer than now-1 (the newest recorded
// tick) and no older than MaxRewindTick before that.
func ClampView(now, viewTick uint32, frac uint8) (uint32, uint8) {
	if now == 0 {
		return 0, 0
	}
	newest := now - 1
	oldest := uint32(0)
	if newest > MaxRewindTick {
		oldest = newest - MaxRewindTick
	}
	if viewTick >= newest {
		return newest, 0
	}
	if viewTick < oldest {
		return oldest, 0
	}
	return viewTick, frac
}

// Rewind reconstructs player positions at viewTick + frac/256. The caller
// must clamp the view first. ok is false if the tick is not in the ring.
func (h *History) Rewind(viewTick uint32, frac uint8) (pos []Vec, alive []bool, ok bool) {
	e0 := h.at(viewTick)
	if e0 == nil {
		return nil, nil, false
	}
	pos = append([]Vec(nil), e0.pos...)
	alive = append([]bool(nil), e0.alive...)
	if frac == 0 {
		return pos, alive, true
	}
	e1 := h.at(viewTick + 1)
	if e1 == nil || len(e1.pos) != len(e0.pos) {
		return pos, alive, true
	}
	f := int64(frac)
	for i := range pos {
		pos[i].X = int32(int64(e0.pos[i].X) + (int64(e1.pos[i].X)-int64(e0.pos[i].X))*f/256)
		pos[i].Y = int32(int64(e0.pos[i].Y) + (int64(e1.pos[i].Y)-int64(e0.pos[i].Y))*f/256)
		alive[i] = e0.alive[i] && e1.alive[i]
	}
	return pos, alive, true
}
