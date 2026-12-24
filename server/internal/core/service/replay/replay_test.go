package replay

import (
	"encoding/json"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

// playMatch simulates a full 2v2 with pseudo-random inputs and records it.
func playMatch(t *testing.T, ticks int) (*domain.World, *domain.Replay) {
	t.Helper()
	roster := []domain.RosterEntry{{ID: 1, Team: 0, Name: "a"}, {ID: 2, Team: 0, Name: "b"}, {ID: 3, Team: 1, Name: "c"}, {ID: 4, Team: 1, Name: "d"}}
	arena := domain.DefaultArena()
	w := domain.NewWorld(arena, roster, 1234)
	rec := domain.NewRecorder("m1", arena, roster, 1234)
	rng := domain.NewRNG(5)
	seq := map[uint16]uint32{}
	for i := 0; i < ticks && !w.Over; i++ {
		var inputs []domain.PlayerInputs
		for _, r := range roster {
			if rng.Intn(8) == 0 {
				continue
			}
			seq[r.ID]++
			inputs = append(inputs, domain.PlayerInputs{ID: r.ID, Inputs: []domain.Input{{
				Seq: seq[r.ID], Buttons: uint8(rng.Intn(32)), Aim: uint16(rng.Uint32()),
				ViewTick: w.Tick - uint32(rng.Intn(6)), ViewFrac: uint8(rng.Intn(256)),
			}}})
		}
		w.Step(inputs)
		rec.Record(w, inputs)
	}
	return w, rec.Finish(w, false)
}

func TestReplayReproducesMatch(t *testing.T) {
	live, rep := playMatch(t, 5000)
	if err := Verify(rep); err != nil {
		t.Fatal(err)
	}
	w, err := Run(rep, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w.Hash() != live.Hash() || w.Score != live.Score {
		t.Fatalf("replayed score %v live %v", w.Score, live.Score)
	}
	if len(rep.Checkpoints) < 5000/domain.CheckpointEvery {
		t.Fatalf("expected checkpoints, got %d", len(rep.Checkpoints))
	}
}

func TestReplaySurvivesJSONRoundTrip(t *testing.T) {
	_, rep := playMatch(t, 2000)
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var back domain.Replay
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if err := Verify(&back); err != nil {
		t.Fatal(err)
	}
}

func TestReplayDetectsTampering(t *testing.T) {
	_, rep := playMatch(t, 1500)
	rep.Ticks[10].Inputs[0].Inputs[0].Buttons ^= domain.BtnRight
	if err := Verify(rep); err == nil {
		t.Fatal("tampered input log verified")
	}
}
