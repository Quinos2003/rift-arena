// Package replayview turns stored replays into streams the browser replay
// viewer can play: the match is re-simulated from its input log and encoded
// as delta snapshots, so the client needs no simulation of its own beyond
// what it already uses for live play.
package replayview

import (
	"context"
	"errors"
	"sync"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/replay"
)

// Config bounds the work a viewer does for anonymous requests.
type Config struct {
	FrameEvery int // ticks per frame (2 = 30 frames/s)
	MaxRenders int // concurrent re-simulations
	CacheSize  int // rendered streams kept in memory
	ListLimit  int // replays returned by List
}

// DefaultConfig is used by the server binary.
func DefaultConfig() Config {
	return Config{FrameEvery: 2, MaxRenders: 2, CacheSize: 8, ListLimit: 20}
}

// ErrBusy means every render slot is taken; try again shortly.
var ErrBusy = errors.New("replayview: busy")

// ErrUnavailable means the replay is missing, unreadable or from an older
// simulator version. Callers show a fixed message rather than the cause.
var ErrUnavailable = errors.New("replayview: replay unavailable")

// Summary describes one stored match for the replay list.
type Summary struct {
	ID         string   `json:"id"`
	Arena      string   `json:"arena"`
	Ticks      uint32   `json:"ticks"`
	Players    []string `json:"players"`
	EndedEarly bool     `json:"endedEarly"`
}

// Viewer serves replay lists and streams.
type Viewer struct {
	cfg   Config
	store ports.ReplayStore
	slots chan struct{}

	mu        sync.Mutex
	summaries map[string]Summary // replays are immutable once stored
	streams   map[string][]byte
	order     []string // stream cache, oldest first
}

// New creates a viewer.
func New(cfg Config, store ports.ReplayStore) *Viewer {
	return &Viewer{
		cfg: cfg, store: store,
		slots:     make(chan struct{}, cfg.MaxRenders),
		summaries: map[string]Summary{},
		streams:   map[string][]byte{},
	}
}

// List returns the newest stored matches that this server can replay.
func (v *Viewer) List(ctx context.Context) ([]Summary, error) {
	ids, err := v.store.List(ctx, v.cfg.ListLimit)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(ids))
	for _, id := range ids {
		v.mu.Lock()
		s, ok := v.summaries[id]
		v.mu.Unlock()
		if !ok {
			r, err := v.store.Load(ctx, id)
			if err != nil || r.Version != domain.ReplayVersion {
				continue
			}
			s = Summary{ID: r.MatchID, Arena: r.ArenaID, Ticks: r.FinalTick, EndedEarly: r.EndedEarly}
			for _, p := range r.Roster {
				s.Players = append(s.Players, p.Name)
			}
			v.mu.Lock()
			v.summaries[id] = s
			v.mu.Unlock()
		}
		out = append(out, s)
	}
	return out, nil
}

// Stream returns the encoded replay stream for id, rendering it if needed.
func (v *Viewer) Stream(ctx context.Context, id string) ([]byte, error) {
	v.mu.Lock()
	b, ok := v.streams[id]
	v.mu.Unlock()
	if ok {
		return b, nil
	}
	select {
	case v.slots <- struct{}{}:
		defer func() { <-v.slots }()
	default:
		return nil, ErrBusy
	}
	r, err := v.store.Load(ctx, id)
	if err != nil {
		return nil, ErrUnavailable
	}
	b, err = Render(r, v.cfg.FrameEvery)
	if err != nil {
		return nil, ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.streams[id]; !ok {
		v.streams[id] = b
		v.order = append(v.order, id)
		for len(v.order) > v.cfg.CacheSize {
			delete(v.streams, v.order[0])
			v.order = v.order[1:]
		}
	}
	return b, nil
}

// Render re-simulates r and encodes it as a replay stream with one frame
// every frameEvery ticks, plus the final tick. Each frame carries the events
// since the previous one and is a delta against it.
func Render(r *domain.Replay, frameEvery int) ([]byte, error) {
	arena := domain.ArenaByID(r.ArenaID)
	if arena == nil {
		return nil, ErrUnavailable
	}
	welcome := wire.EncodeWelcome(wire.Welcome{
		PlayerID: wire.SpectatorID, TickRate: domain.TickRate,
		SnapRate: uint8(domain.TickRate / frameEvery), Arena: arena, Roster: r.Roster,
	})
	var (
		frames [][]byte
		prev   *domain.Snapshot
		events []domain.Event
	)
	emit := func(w *domain.World) {
		snap := w.Snapshot()
		frames = append(frames, wire.EncodeSnapshot(wire.SnapshotMsg{Snap: snap, Events: events}, prev))
		prev, events = snap, nil
	}
	w, err := replay.Run(r, func(w *domain.World) {
		events = append(events, w.Events...)
		if w.Tick%uint32(frameEvery) == 0 || w.Tick == r.FinalTick {
			emit(w)
		}
	})
	if err != nil {
		return nil, err
	}
	if prev == nil || prev.Tick != w.Tick || len(events) > 0 {
		emit(w) // an abandoned match ends after the last logged tick
	}
	if len(frames) > wire.MaxReplayFrames {
		return nil, errors.New("replayview: match too long to stream")
	}
	return wire.EncodeReplayStream(welcome, uint8(frameEvery), frames), nil
}
