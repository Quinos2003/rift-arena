// Package replay re-runs recorded matches from their input logs.
package replay

import (
	"fmt"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

// Run rebuilds the world from a replay. onTick, if set, is called after every
// tick (for spectating or rendering). It returns the final world.
func Run(r *domain.Replay, onTick func(*domain.World)) (*domain.World, error) {
	if r.Version != domain.ReplayVersion {
		return nil, fmt.Errorf("replay: version %d, simulator is %d", r.Version, domain.ReplayVersion)
	}
	arena := domain.ArenaByID(r.ArenaID)
	if arena == nil {
		return nil, fmt.Errorf("replay: unknown arena %q", r.ArenaID)
	}
	w := domain.NewWorld(arena, r.Roster, r.Seed)
	next := 0
	for w.Tick < r.FinalTick {
		var inputs []domain.PlayerInputs
		if next < len(r.Ticks) && r.Ticks[next].Tick == w.Tick+1 {
			inputs = r.Ticks[next].Inputs
			next++
		}
		w.Step(inputs)
		if w.Over && w.Tick < r.FinalTick {
			return w, fmt.Errorf("replay: match ended at tick %d, log runs to %d", w.Tick, r.FinalTick)
		}
		if onTick != nil {
			onTick(w)
		}
	}
	if r.EndedEarly && !w.Over {
		w.End()
	}
	return w, nil
}

// Verify replays r and checks every checkpoint and the final hash.
func Verify(r *domain.Replay) error {
	cps := map[uint32]uint64{}
	for _, c := range r.Checkpoints {
		cps[c.Tick] = c.Hash
	}
	var mismatch error
	w, err := Run(r, func(w *domain.World) {
		if want, ok := cps[w.Tick]; ok && mismatch == nil && w.Hash() != want {
			mismatch = fmt.Errorf("replay: hash mismatch at tick %d", w.Tick)
		}
	})
	if err != nil {
		return err
	}
	if mismatch != nil {
		return mismatch
	}
	if w.Hash() != r.FinalHash {
		return fmt.Errorf("replay: final hash mismatch at tick %d", w.Tick)
	}
	return nil
}
