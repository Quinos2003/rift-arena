package domain

import (
	"encoding/binary"
	"hash/fnv"
	"sort"
)

// Input is one client simulation step.
type Input struct {
	Seq      uint32 `json:"s"`
	Buttons  uint8  `json:"b"`
	Aim      uint16 `json:"a"`
	ViewTick uint32 `json:"v"`
	ViewFrac uint8  `json:"f"`
}

// PlayerInputs are the inputs applied for one player in one tick, in seq order.
type PlayerInputs struct {
	ID     uint16  `json:"id"`
	Inputs []Input `json:"in"`
}

// RosterEntry describes a player fixed at match start.
type RosterEntry struct {
	ID   uint16 `json:"id"`
	Team uint8  `json:"team"`
	Name string `json:"name"`
}

// Player is the authoritative state of one participant.
type Player struct {
	ID        uint16
	Team      uint8
	Name      string
	Pos       Vec
	Aim       uint16
	HP        int32
	Alive     bool
	RespawnAt uint32
	NextFire  uint32
	Kills     uint16
	Deaths    uint16
	LastSeq   uint32
	Weapon    uint8
}

// Event kinds.
const (
	EvShot uint8 = 1
	EvKill uint8 = 2
)

// Event is a cosmetic or scoring occurrence in one tick. For EvShot, A is the
// shooter and B the victim id (0 = miss). For EvKill, A killed B.
type Event struct {
	Kind uint8
	A, B uint16
	From Vec
	To   Vec
}

// World is the whole match state. Step is a pure function of the world and
// the inputs for the tick: no clocks, no map iteration, seeded randomness.
type World struct {
	Tick    uint32
	Arena   *Arena
	Players []*Player // sorted by ID, fixed for the match
	Score   [2]uint16
	Over    bool
	Winner  int8 // 0 or 1, -1 draw; valid when Over
	Events  []Event

	rng  *RNG
	hist History
}

// NewWorld spawns the roster. Player ids must be unique and non-zero.
func NewWorld(a *Arena, roster []RosterEntry, seed uint64) *World {
	w := &World{Arena: a, rng: NewRNG(seed), Winner: -1}
	sorted := append([]RosterEntry(nil), roster...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	perTeam := [2]int{}
	for _, r := range sorted {
		p := &Player{ID: r.ID, Team: r.Team, Name: r.Name, HP: MaxHP, Alive: true}
		sp := a.Spawns[r.Team]
		p.Pos = sp[perTeam[r.Team]%len(sp)]
		perTeam[r.Team]++
		w.Players = append(w.Players, p)
	}
	w.hist.Record(0, w.Players)
	return w
}

// Player returns the player with id, or nil.
func (w *World) Player(id uint16) *Player {
	for _, p := range w.Players {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func (w *World) index(id uint16) int {
	for i, p := range w.Players {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// Step advances the world by one tick. inputs may be in any order; at most
// one entry per player is honoured.
func (w *World) Step(inputs []PlayerInputs) {
	if w.Over {
		return
	}
	w.Events = w.Events[:0]
	w.Tick++
	for _, p := range w.Players {
		if !p.Alive && w.Tick >= p.RespawnAt {
			sp := w.Arena.Spawns[p.Team]
			p.Pos = sp[w.rng.Intn(len(sp))]
			p.HP, p.Alive = MaxHP, true
		}
	}
	for _, p := range w.Players {
		for _, pi := range inputs {
			if pi.ID != p.ID {
				continue
			}
			for _, in := range pi.Inputs {
				w.apply(p, in)
			}
			break
		}
	}
	w.hist.Record(w.Tick, w.Players)
	w.checkEnd()
}

func (w *World) apply(p *Player, in Input) {
	p.LastSeq = in.Seq
	p.Aim = in.Aim
	if !p.Alive {
		return
	}
	p.Pos = w.Arena.Move(p.Pos, in.Buttons)
	if wp, ok := selectedWeapon(in.Buttons); ok && wp != p.Weapon {
		p.Weapon = wp
		p.NextFire = max(p.NextFire, w.Tick+SwitchDelay)
	}
	if in.Buttons&BtnFire != 0 && w.Tick >= p.NextFire {
		p.NextFire = w.Tick + Weapons[p.Weapon].Cooldown
		w.fire(p, in)
	}
}

// fire resolves a hitscan shot against the world as the shooter saw it.
func (w *World) fire(shooter *Player, in Input) {
	vt, vf := ClampView(w.Tick, in.ViewTick, in.ViewFrac)
	pos, alive, ok := w.hist.Rewind(vt, vf)
	if !ok {
		pos = make([]Vec, len(w.Players))
		alive = make([]bool, len(w.Players))
		for i, p := range w.Players {
			pos[i], alive[i] = p.Pos, p.Alive
		}
	}
	skip := make([]bool, len(w.Players))
	for i, p := range w.Players {
		skip[i] = p == shooter || p.Team == shooter.Team || !alive[i] || !p.Alive
	}
	wp := Weapons[shooter.Weapon]
	first := int(in.Aim) - (wp.Pellets-1)*int(wp.Spread)/2
	for k := 0; k < wp.Pellets; k++ {
		aim := uint16(first + k*int(wp.Spread)) // wraps around the circle
		res := TraceShotRange(w.Arena, shooter.Pos, aim, wp.Range, pos, skip)
		ev := Event{Kind: EvShot, A: shooter.ID, From: shooter.Pos, To: res.End}
		if res.Victim < 0 {
			w.Events = append(w.Events, ev)
			continue
		}
		v := w.Players[res.Victim]
		ev.B = v.ID
		w.Events = append(w.Events, ev)
		v.HP -= wp.Damage
		if v.HP <= 0 {
			v.HP, v.Alive = 0, false
			v.RespawnAt = w.Tick + RespawnTicks
			v.Deaths++
			shooter.Kills++
			w.Score[shooter.Team]++
			w.Events = append(w.Events, Event{Kind: EvKill, A: shooter.ID, B: v.ID})
			skip[res.Victim] = true // later pellets pass through the body
		}
	}
}

func (w *World) checkEnd() {
	switch {
	case w.Score[0] >= KillTarget:
		w.Over, w.Winner = true, 0
	case w.Score[1] >= KillTarget:
		w.Over, w.Winner = true, 1
	case w.Tick >= MatchTicks:
		w.End()
	}
}

// End stops the match and decides the winner on score.
func (w *World) End() {
	w.Over = true
	switch {
	case w.Score[0] > w.Score[1]:
		w.Winner = 0
	case w.Score[1] > w.Score[0]:
		w.Winner = 1
	default:
		w.Winner = -1
	}
}

// Hash is a stable digest of the full simulation state, used to verify
// determinism and replays.
func (w *World) Hash() uint64 {
	h := fnv.New64a()
	var b [8]byte
	put := func(v uint64) {
		binary.LittleEndian.PutUint64(b[:], v)
		h.Write(b[:])
	}
	put(uint64(w.Tick))
	put(uint64(w.Score[0])<<16 | uint64(w.Score[1]))
	put(w.rng.state)
	for _, p := range w.Players {
		put(uint64(p.ID))
		put(uint64(uint32(p.Pos.X))<<32 | uint64(uint32(p.Pos.Y)))
		put(uint64(p.Aim)<<32 | uint64(uint32(p.HP)))
		alive := uint64(0)
		if p.Alive {
			alive = 1
		}
		put(alive<<63 | uint64(p.RespawnAt)<<16 | uint64(p.Kills))
		put(uint64(p.NextFire)<<32 | uint64(p.Deaths)<<16)
		put(uint64(p.LastSeq) | uint64(p.Weapon)<<32)
	}
	return h.Sum64()
}
