package domain

// FlagAlive marks a living entity in EntityState.Flags.
const FlagAlive uint8 = 1

// EntityState is the replicated view of one player.
type EntityState struct {
	ID     uint16 `json:"id"`
	Team   uint8  `json:"team"`
	X      int32  `json:"x"`
	Y      int32  `json:"y"`
	Aim    uint16 `json:"aim"`
	HP     uint8  `json:"hp"`
	Flags  uint8  `json:"flags"`
	Kills  uint16 `json:"kills"`
	Deaths uint16 `json:"deaths"`
}

// Snapshot is the replicated world at one tick. Entities are sorted by ID.
type Snapshot struct {
	Tick      uint32        `json:"tick"`
	Score     [2]uint16     `json:"score"`
	TicksLeft uint32        `json:"ticksLeft"`
	Entities  []EntityState `json:"entities"`
}

// Snapshot captures the replicated state of the world.
func (w *World) Snapshot() *Snapshot {
	s := &Snapshot{Tick: w.Tick, Score: w.Score}
	if w.Tick < MatchTicks {
		s.TicksLeft = MatchTicks - w.Tick
	}
	for _, p := range w.Players {
		var flags uint8
		if p.Alive {
			flags |= FlagAlive
		}
		flags |= p.Weapon << FlagWeaponShift
		s.Entities = append(s.Entities, EntityState{
			ID: p.ID, Team: p.Team, X: p.Pos.X, Y: p.Pos.Y, Aim: p.Aim,
			HP: uint8(p.HP), Flags: flags, Kills: p.Kills, Deaths: p.Deaths,
		})
	}
	return s
}

// Entity returns the state for id, or nil.
func (s *Snapshot) Entity(id uint16) *EntityState {
	for i := range s.Entities {
		if s.Entities[i].ID == id {
			return &s.Entities[i]
		}
	}
	return nil
}
