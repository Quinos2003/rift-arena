package domain

// ReplayVersion changes whenever simulation rules change in a way that makes
// old input logs replay differently.
const ReplayVersion = 2

// CheckpointEvery is the tick interval between recorded state hashes.
const CheckpointEvery = 600

// TickInputs are the inputs applied in one tick. Ticks with no inputs are
// omitted from the log.
type TickInputs struct {
	Tick   uint32         `json:"t"`
	Inputs []PlayerInputs `json:"i"`
}

// Checkpoint is the world hash after a tick.
type Checkpoint struct {
	Tick uint32 `json:"t"`
	Hash uint64 `json:"h"`
}

// Replay is everything needed to reproduce a match: seed, roster, map and
// the exact inputs applied per tick, plus hashes to verify against.
type Replay struct {
	Version     int           `json:"version"`
	MatchID     string        `json:"matchId"`
	ArenaID     string        `json:"arenaId"`
	Seed        uint64        `json:"seed"`
	Roster      []RosterEntry `json:"roster"`
	Ticks       []TickInputs  `json:"ticks"`
	Checkpoints []Checkpoint  `json:"checkpoints"`
	FinalTick   uint32        `json:"finalTick"`
	FinalHash   uint64        `json:"finalHash"`
	EndedEarly  bool          `json:"endedEarly"`
}

// Recorder builds a Replay alongside a live World.
type Recorder struct{ r *Replay }

// NewRecorder starts a log for a world created with the same arguments.
func NewRecorder(matchID string, arena *Arena, roster []RosterEntry, seed uint64) *Recorder {
	return &Recorder{r: &Replay{
		Version: ReplayVersion, MatchID: matchID, ArenaID: arena.ID, Seed: seed,
		Roster: append([]RosterEntry(nil), roster...),
	}}
}

// Record logs the inputs applied by World.Step for the world's current tick
// and records a checkpoint when due. Call it right after Step.
func (rec *Recorder) Record(w *World, inputs []PlayerInputs) {
	if len(inputs) > 0 {
		cp := make([]PlayerInputs, len(inputs))
		for i, pi := range inputs {
			cp[i] = PlayerInputs{ID: pi.ID, Inputs: append([]Input(nil), pi.Inputs...)}
		}
		rec.r.Ticks = append(rec.r.Ticks, TickInputs{Tick: w.Tick, Inputs: cp})
	}
	if w.Tick%CheckpointEvery == 0 {
		rec.r.Checkpoints = append(rec.r.Checkpoints, Checkpoint{Tick: w.Tick, Hash: w.Hash()})
	}
}

// Finish seals the log with the final state.
func (rec *Recorder) Finish(w *World, endedEarly bool) *Replay {
	rec.r.FinalTick = w.Tick
	rec.r.FinalHash = w.Hash()
	rec.r.EndedEarly = endedEarly
	return rec.r
}

// ArenaByID resolves arenas referenced by replays and matches.
func ArenaByID(id string) *Arena {
	switch id {
	case "foundry":
		return DefaultArena()
	case "canyon":
		return CanyonArena()
	case "twin-gates":
		return TwinGatesArena()
	case "open":
		return OpenArena()
	}
	return nil
}
