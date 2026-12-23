package wire

import (
	"errors"
	"sort"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

// Field mask bits for an entity in a snapshot delta.
const (
	fX      uint8 = 1 << 0
	fY      uint8 = 1 << 1
	fAim    uint8 = 1 << 2
	fHP     uint8 = 1 << 3
	fFlags  uint8 = 1 << 4
	fKills  uint8 = 1 << 5
	fDeaths uint8 = 1 << 6
	fNew    uint8 = 1 << 7 // entity absent from base: all fields absolute + team
)

// ErrMissingBase means the delta references a snapshot the receiver no
// longer has; the receiver should keep acking its newest snapshot and the
// server will fall back to a full snapshot.
var ErrMissingBase = errors.New("wire: delta base snapshot not available")

// SnapshotMsg is one snapshot addressed to one client.
type SnapshotMsg struct {
	BaseTick     uint32 // 0 = full snapshot
	LastInputSeq uint32
	Snap         *domain.Snapshot
	Events       []domain.Event
}

// EncodeSnapshot writes m.Snap as a delta against base (nil = full).
func EncodeSnapshot(m SnapshotMsg, base *domain.Snapshot) []byte {
	s := m.Snap
	w := Writer{}
	w.U8(MsgSnapshot)
	w.U32(s.Tick)
	baseTick := uint32(0)
	if base != nil {
		baseTick = base.Tick
	}
	w.U32(baseTick)
	w.U32(m.LastInputSeq)
	w.Uv(uint64(s.Score[0]))
	w.Uv(uint64(s.Score[1]))
	w.Uv(uint64(s.TicksLeft))

	type change struct {
		e    domain.EntityState
		b    *domain.EntityState
		mask uint8
	}
	var changes []change
	for _, e := range s.Entities {
		var b *domain.EntityState
		if base != nil {
			b = base.Entity(e.ID)
		}
		if b == nil {
			changes = append(changes, change{e: e, mask: fNew | fX | fY | fAim | fHP | fFlags | fKills | fDeaths})
			continue
		}
		var mask uint8
		if e.X != b.X {
			mask |= fX
		}
		if e.Y != b.Y {
			mask |= fY
		}
		if e.Aim != b.Aim {
			mask |= fAim
		}
		if e.HP != b.HP {
			mask |= fHP
		}
		if e.Flags != b.Flags {
			mask |= fFlags
		}
		if e.Kills != b.Kills {
			mask |= fKills
		}
		if e.Deaths != b.Deaths {
			mask |= fDeaths
		}
		if mask != 0 {
			changes = append(changes, change{e: e, b: b, mask: mask})
		}
	}
	w.Uv(uint64(len(changes)))
	for _, c := range changes {
		w.Uv(uint64(c.e.ID))
		w.U8(c.mask)
		var bx, by int32
		if c.mask&fNew != 0 {
			w.U8(c.e.Team)
		} else {
			bx, by = c.b.X, c.b.Y
		}
		if c.mask&fX != 0 {
			w.Zz(int64(c.e.X) - int64(bx))
		}
		if c.mask&fY != 0 {
			w.Zz(int64(c.e.Y) - int64(by))
		}
		if c.mask&fAim != 0 {
			w.U16(c.e.Aim)
		}
		if c.mask&fHP != 0 {
			w.U8(c.e.HP)
		}
		if c.mask&fFlags != 0 {
			w.U8(c.e.Flags)
		}
		if c.mask&fKills != 0 {
			w.Uv(uint64(c.e.Kills))
		}
		if c.mask&fDeaths != 0 {
			w.Uv(uint64(c.e.Deaths))
		}
	}
	var removed []uint16
	if base != nil {
		for _, b := range base.Entities {
			if s.Entity(b.ID) == nil {
				removed = append(removed, b.ID)
			}
		}
	}
	w.Uv(uint64(len(removed)))
	for _, id := range removed {
		w.Uv(uint64(id))
	}
	w.Uv(uint64(len(m.Events)))
	for _, e := range m.Events {
		w.U8(e.Kind)
		w.Uv(uint64(e.A))
		w.Uv(uint64(e.B))
		if e.Kind == domain.EvShot {
			w.Zz(int64(e.From.X))
			w.Zz(int64(e.From.Y))
			w.Zz(int64(e.To.X))
			w.Zz(int64(e.To.Y))
		}
	}
	return w.B
}

// SnapshotBaseTick peeks at the base tick of an encoded snapshot.
func SnapshotBaseTick(b []byte) uint32 {
	r := Reader{B: b}
	r.U8()
	r.U32()
	return r.U32()
}

// DecodeSnapshot rebuilds the full snapshot. lookup resolves the base tick
// from the receiver's own history.
func DecodeSnapshot(b []byte, lookup func(tick uint32) *domain.Snapshot) (SnapshotMsg, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgSnapshot); err != nil {
		return SnapshotMsg{}, err
	}
	s := &domain.Snapshot{Tick: r.U32()}
	baseTick := r.U32()
	m := SnapshotMsg{BaseTick: baseTick, LastInputSeq: r.U32(), Snap: s}
	s.Score[0] = uint16(r.Uv())
	s.Score[1] = uint16(r.Uv())
	s.TicksLeft = uint32(r.Uv())

	ents := map[uint16]domain.EntityState{}
	if baseTick != 0 {
		var base *domain.Snapshot
		if lookup != nil {
			base = lookup(baseTick)
		}
		if base == nil || base.Tick != baseTick {
			return SnapshotMsg{}, ErrMissingBase
		}
		for _, e := range base.Entities {
			ents[e.ID] = e
		}
	}
	n := r.Uv()
	for i := uint64(0); i < n && r.Err == nil; i++ {
		id := uint16(r.Uv())
		mask := r.U8()
		e, ok := ents[id]
		if mask&fNew != 0 {
			e = domain.EntityState{ID: id, Team: r.U8()}
		} else if !ok {
			return SnapshotMsg{}, errors.New("wire: delta for unknown entity")
		}
		if mask&fX != 0 {
			e.X = int32(int64(e.X) + r.Zz())
		}
		if mask&fY != 0 {
			e.Y = int32(int64(e.Y) + r.Zz())
		}
		if mask&fAim != 0 {
			e.Aim = r.U16()
		}
		if mask&fHP != 0 {
			e.HP = r.U8()
		}
		if mask&fFlags != 0 {
			e.Flags = r.U8()
		}
		if mask&fKills != 0 {
			e.Kills = uint16(r.Uv())
		}
		if mask&fDeaths != 0 {
			e.Deaths = uint16(r.Uv())
		}
		ents[id] = e
	}
	n = r.Uv()
	for i := uint64(0); i < n && r.Err == nil; i++ {
		delete(ents, uint16(r.Uv()))
	}
	n = r.Uv()
	for i := uint64(0); i < n && r.Err == nil; i++ {
		e := domain.Event{Kind: r.U8(), A: uint16(r.Uv()), B: uint16(r.Uv())}
		if e.Kind == domain.EvShot {
			e.From = domain.Vec{X: int32(r.Zz()), Y: int32(r.Zz())}
			e.To = domain.Vec{X: int32(r.Zz()), Y: int32(r.Zz())}
		}
		m.Events = append(m.Events, e)
	}
	if r.Err != nil {
		return SnapshotMsg{}, r.Err
	}
	for _, e := range ents {
		s.Entities = append(s.Entities, e)
	}
	sort.Slice(s.Entities, func(i, j int) bool { return s.Entities[i].ID < s.Entities[j].ID })
	return m, nil
}
