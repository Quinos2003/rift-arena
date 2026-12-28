package predict

import (
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
)

func newClient() (*Client, *domain.World) {
	roster := []domain.RosterEntry{{ID: 1, Team: 0}, {ID: 2, Team: 1}}
	w := domain.NewWorld(domain.DefaultArena(), roster, 1)
	c := New(wire.Welcome{PlayerID: 1, Arena: w.Arena, Roster: roster})
	c.Pos, c.Alive = w.Player(1).Pos, true
	return c, w
}

func snapFor(w *domain.World, lastSeq uint32) []byte {
	return wire.EncodeSnapshot(wire.SnapshotMsg{LastInputSeq: lastSeq, Snap: w.Snapshot()}, nil)
}

// A server that lags k inputs behind the client must reconcile to exactly
// the client's predicted position: no correction, no misprediction.
func TestReconcileReplaysPendingInputs(t *testing.T) {
	c, w := newClient()
	rng := domain.NewRNG(3)
	var sent []domain.Input
	const lag = 7
	for i := 0; i < 400; i++ {
		sent = append(sent, c.Step(uint8(rng.Intn(16)), 0))
		if len(sent) > lag {
			in := sent[0]
			sent = sent[1:]
			w.Step([]domain.PlayerInputs{{ID: 1, Inputs: []domain.Input{in}}})
			before := c.Pos
			if err := c.HandleSnapshot(snapFor(w, in.Seq)); err != nil {
				t.Fatal(err)
			}
			if c.Pos != before {
				t.Fatalf("step %d: reconciliation moved a correct prediction %+v -> %+v", i, before, c.Pos)
			}
			if c.Pending() != lag {
				t.Fatalf("pending %d want %d", c.Pending(), lag)
			}
		}
	}
	if c.Mispredictions != 0 {
		t.Fatalf("mispredictions %d", c.Mispredictions)
	}
}

func TestReconcileAdoptsServerCorrection(t *testing.T) {
	c, w := newClient()
	c.Step(domain.BtnRight, 0)
	c.Step(domain.BtnRight, 0)
	// The server never got input 1 and moved us elsewhere (e.g. a respawn).
	w.Player(1).Pos = domain.Vec{X: 5000, Y: 5000}
	w.Step([]domain.PlayerInputs{{ID: 1, Inputs: []domain.Input{{Seq: 1}}}})
	if err := c.HandleSnapshot(snapFor(w, 1)); err != nil {
		t.Fatal(err)
	}
	want := w.Arena.Move(domain.Vec{X: 5000, Y: 5000}, domain.BtnRight) // input 2 replayed
	if c.Pos != want || c.Mispredictions != 1 {
		t.Fatalf("pos %+v want %+v, mispredictions %d", c.Pos, want, c.Mispredictions)
	}
}

func TestInterpolationBetweenSnapshots(t *testing.T) {
	c, _ := newClient()
	mk := func(tick uint32, x int32) []byte {
		s := &domain.Snapshot{Tick: tick, Entities: []domain.EntityState{{ID: 2, X: x, Y: 100, Flags: 1}}}
		return wire.EncodeSnapshot(wire.SnapshotMsg{Snap: s}, nil)
	}
	for _, b := range [][]byte{mk(10, 1000), mk(12, 2000)} {
		if err := c.HandleSnapshot(b); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := c.Interpolated(2, 11); p.X != 1500 {
		t.Fatalf("midpoint x %d", p.X)
	}
	if p, _ := c.Interpolated(2, 10.5); p.X != 1250 {
		t.Fatalf("quarter x %d", p.X)
	}
	if p, _ := c.Interpolated(2, 20); p.X != 2000 {
		t.Fatalf("past newest should hold last, x %d", p.X)
	}
}

func TestStaleSnapshotIgnored(t *testing.T) {
	c, w := newClient()
	w.Step(nil)
	w.Step(nil)
	newer := snapFor(w, 0)
	_ = c.HandleSnapshot(newer)
	old := &domain.Snapshot{Tick: 1, Entities: []domain.EntityState{{ID: 1, X: 1, Y: 1, Flags: 1}}}
	_ = c.HandleSnapshot(wire.EncodeSnapshot(wire.SnapshotMsg{Snap: old}, nil))
	if c.Latest.Tick != 2 || c.Pos.X == 1 {
		t.Fatal("reordered old snapshot was applied")
	}
}
