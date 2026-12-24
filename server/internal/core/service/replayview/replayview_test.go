package replayview

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/replay"
)

type memStore struct {
	mu    sync.Mutex
	reps  map[string]*domain.Replay
	ids   []string // newest first
	loads int
}

func (m *memStore) Save(_ context.Context, r *domain.Replay) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reps == nil {
		m.reps = map[string]*domain.Replay{}
	}
	m.reps[r.MatchID] = r
	m.ids = append([]string{r.MatchID}, m.ids...)
	return r.MatchID, nil
}

func (m *memStore) Load(_ context.Context, id string) (*domain.Replay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loads++
	r, ok := m.reps[id]
	if !ok {
		return nil, errors.New("not found: /some/internal/path")
	}
	return r, nil
}

func (m *memStore) List(_ context.Context, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.ids[:min(limit, len(m.ids))]...), nil
}

// record plays a short scripted match on the open arena and returns its replay.
func record(id string, ticks int) *domain.Replay {
	roster := []domain.RosterEntry{{ID: 1, Team: domain.TeamA, Name: "a"}, {ID: 2, Team: domain.TeamB, Name: "b"}}
	arena := domain.OpenArena()
	w := domain.NewWorld(arena, roster, 42)
	rec := domain.NewRecorder(id, arena, roster, 42)
	for i := 1; i <= ticks && !w.Over; i++ {
		in := []domain.PlayerInputs{
			{ID: 1, Inputs: []domain.Input{{Seq: uint32(i), Buttons: domain.BtnFire | domain.BtnDown*uint8(i/40%2), ViewTick: w.Tick}}},
			{ID: 2, Inputs: []domain.Input{{Seq: uint32(i), Buttons: domain.BtnUp, Aim: 32768, ViewTick: w.Tick}}},
		}
		w.Step(in)
		rec.Record(w, in)
	}
	return rec.Finish(w, false)
}

func decodeFrames(t *testing.T, b []byte) (wire.ReplayStream, []wire.SnapshotMsg) {
	t.Helper()
	s, err := wire.DecodeReplayStream(b)
	if err != nil {
		t.Fatal(err)
	}
	var out []wire.SnapshotMsg
	var prev *domain.Snapshot
	for i, f := range s.Frames {
		m, err := wire.DecodeSnapshot(f, func(tick uint32) *domain.Snapshot {
			if prev != nil && prev.Tick == tick {
				return prev
			}
			return nil
		})
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		prev = m.Snap
		out = append(out, m)
	}
	return s, out
}

func TestRenderMatchesTheSimulation(t *testing.T) {
	rep := record("m-1", 301)
	b, err := Render(rep, 2)
	if err != nil {
		t.Fatal(err)
	}
	s, frames := decodeFrames(t, b)
	if s.Welcome.PlayerID != wire.SpectatorID || s.Welcome.Arena.ID != "open" || len(s.Welcome.Roster) != 2 || s.FrameEvery != 2 {
		t.Fatalf("header %+v", s.Welcome)
	}
	shots := 0
	final, err := replay.Run(rep, func(w *domain.World) {
		for _, e := range w.Events {
			if e.Kind == domain.EvShot {
				shots++
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	for i, f := range frames {
		want := uint32(2 * (i + 1))
		if i == len(frames)-1 {
			want = rep.FinalTick
		}
		if f.Snap.Tick != want {
			t.Fatalf("frame %d is tick %d, want %d", i, f.Snap.Tick, want)
		}
		if i > 0 && f.BaseTick != frames[i-1].Snap.Tick {
			t.Fatalf("frame %d not a delta against the previous frame", i)
		}
		for _, e := range f.Events {
			if e.Kind == domain.EvShot {
				got++
			}
		}
	}
	if got != shots || shots == 0 {
		t.Fatalf("stream has %d shots, simulation %d", got, shots)
	}
	last := frames[len(frames)-1].Snap
	if fmt.Sprint(*last) != fmt.Sprint(*final.Snapshot()) {
		t.Fatalf("final frame %+v\nsimulation %+v", last, final.Snapshot())
	}
}

func TestStreamCachesAndEvicts(t *testing.T) {
	st := &memStore{}
	for i := 0; i < 3; i++ {
		_, _ = st.Save(context.Background(), record(fmt.Sprintf("m-%d", i), 60))
	}
	cfg := DefaultConfig()
	cfg.CacheSize = 2
	v := New(cfg, st)
	ctx := context.Background()
	for _, id := range []string{"m-0", "m-0", "m-1", "m-2", "m-0"} {
		if _, err := v.Stream(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	// m-0 rendered, cached; m-1 and m-2 rendered and m-0 evicted; m-0 again.
	if st.loads != 4 {
		t.Fatalf("%d loads, want 4", st.loads)
	}
}

func TestStreamFailuresAreOpaque(t *testing.T) {
	st := &memStore{}
	old := record("m-old", 30)
	old.Version = domain.ReplayVersion - 1
	_, _ = st.Save(context.Background(), old)
	_, _ = st.Save(context.Background(), record("m-ok", 30))
	v := New(DefaultConfig(), st)
	for _, id := range []string{"m-old", "missing"} {
		if _, err := v.Stream(context.Background(), id); !errors.Is(err, ErrUnavailable) || err.Error() != ErrUnavailable.Error() {
			t.Fatalf("%s: %v", id, err)
		}
	}
	for range DefaultConfig().MaxRenders {
		v.slots <- struct{}{}
	}
	if _, err := v.Stream(context.Background(), "m-ok"); !errors.Is(err, ErrBusy) {
		t.Fatalf("all slots taken: %v", err)
	}
}

func TestListSkipsUnplayableAndCaches(t *testing.T) {
	st := &memStore{}
	old := record("m-old", 30)
	old.Version = domain.ReplayVersion - 1
	_, _ = st.Save(context.Background(), old)
	_, _ = st.Save(context.Background(), record("m-new", 30))
	v := New(DefaultConfig(), st)
	for range 2 {
		got, err := v.List(context.Background())
		if err != nil || len(got) != 1 || got[0].ID != "m-new" || got[0].Arena != "open" || len(got[0].Players) != 2 {
			t.Fatalf("list %+v %v", got, err)
		}
	}
	if st.loads != 3 { // m-new once, m-old twice (not cached because unplayable)
		t.Fatalf("%d loads", st.loads)
	}
}
