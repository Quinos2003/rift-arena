package game

import (
	"sync"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Spectators watch the match SpectatorDelay ticks behind real time, so a
// player cannot use a second tab to see enemy positions live. They get the
// same delta snapshots as players, acked through Input messages whose
// inputs are ignored.

type spectator struct {
	conn    ports.Conn
	ackTick uint32
	heard   bool
	gone    bool
}

// frame is one delayed snapshot plus the events since the previous frame.
type frame struct {
	snap   *domain.Snapshot
	events []domain.Event
}

type spectators struct {
	mu     sync.Mutex // guards closed and sends on joins
	closed bool
	joins  chan ports.Conn

	list    []*spectator
	pending []frame                               // produced, not yet old enough to show
	events  []domain.Event                        // since the last frame
	sent    [domain.HistoryTicks]*domain.Snapshot // emitted frames, for delta bases
	last    uint32                                // tick of the newest emitted frame
}

// Spectate hands a watcher's connection to the room. It is safe to call from
// any goroutine. It reports false when the match is over or the join queue is
// full; the caller then owns the connection.
func (r *Room) Spectate(c ports.Conn) bool {
	s := &r.specs
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.joins <- c:
		return true
	default:
		return false
	}
}

// Spectators returns the number of watchers attached right now.
func (r *Room) Spectators() int { return len(r.specs.list) }

func (r *Room) adoptSpectators() {
	s := &r.specs
	for {
		select {
		case c := <-s.joins:
			if len(s.list) >= r.cfg.MaxSpectators {
				_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectFull}))
				_ = c.Close()
				continue
			}
			sp := &spectator{conn: c}
			s.list = append(s.list, sp)
			r.welcomeSpectator(sp)
		default:
			return
		}
	}
}

func (r *Room) welcomeSpectator(sp *spectator) {
	_ = sp.conn.Send(wire.EncodeWelcome(wire.Welcome{
		PlayerID: wire.SpectatorID, Tick: r.specs.last,
		TickRate: domain.TickRate, SnapRate: uint8(domain.TickRate / r.cfg.SnapshotEvery),
		Arena: r.arena, Roster: r.roster,
	}))
}

// drainSpectators reads acks and pings; anything else, including inputs, is
// ignored, so a watcher can never steer a player.
func (r *Room) drainSpectators() {
	for _, sp := range r.specs.list {
		for n := 0; !sp.gone && n < r.cfg.MaxMsgsPerTick; n++ {
			var b []byte
			select {
			case msg, ok := <-sp.conn.Recv():
				if !ok {
					sp.gone = true
					continue
				}
				b = msg
			default:
				n = r.cfg.MaxMsgsPerTick
				continue
			}
			sp.heard = true
			switch wire.Type(b) {
			case wire.MsgInput:
				if m, err := wire.DecodeInput(b); err == nil && m.AckTick > sp.ackTick && m.AckTick <= r.specs.last {
					sp.ackTick = m.AckTick
				}
			case wire.MsgPing:
				if ts, err := wire.DecodeTimestamp(b); err == nil {
					_ = sp.conn.Send(wire.EncodePong(ts))
				}
			}
		}
	}
	keep := r.specs.list[:0]
	for _, sp := range r.specs.list {
		if !sp.gone {
			keep = append(keep, sp)
		}
	}
	r.specs.list = keep
}

// replicateSpectators queues this tick's state and sends every frame that is
// now at least SpectatorDelay ticks old. At match end it flushes the rest.
func (r *Room) replicateSpectators(snap *domain.Snapshot, snapTick bool) {
	s := &r.specs
	s.events = append(s.events, r.world.Events...)
	if over := len(s.events) - r.cfg.MaxEvents; over > 0 {
		s.events = s.events[over:]
	}
	if snapTick {
		s.pending = append(s.pending, frame{snap: snap, events: s.events})
		s.events = nil
	}
	now := r.world.Tick
	n := 0
	for n < len(s.pending) && (r.world.Over || s.pending[n].snap.Tick+uint32(r.cfg.SpectatorDelay) <= now) {
		r.sendFrame(s.pending[n])
		n++
	}
	s.pending = s.pending[n:]
	if now%welcomeResendTicks == 0 {
		for _, sp := range s.list {
			if !sp.heard {
				r.welcomeSpectator(sp)
			}
		}
	}
}

func (r *Room) sendFrame(f frame) {
	s := &r.specs
	s.sent[f.snap.Tick%domain.HistoryTicks] = f.snap
	s.last = f.snap.Tick
	for _, sp := range s.list {
		var base *domain.Snapshot
		if sp.ackTick != 0 && f.snap.Tick-sp.ackTick < domain.HistoryTicks {
			if b := s.sent[sp.ackTick%domain.HistoryTicks]; b != nil && b.Tick == sp.ackTick {
				base = b
			}
		}
		msg := wire.EncodeSnapshot(wire.SnapshotMsg{Snap: f.snap, Events: f.events}, base)
		_ = sp.conn.Send(msg)
		if r.probe != nil {
			r.probe.ObserveSend(len(msg))
		}
	}
}

// endSpectators tells every watcher the result and closes them. It also
// refuses later Spectate calls and closes any join still queued.
func (r *Room) endSpectators() {
	s := &r.specs
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	for _, f := range s.pending {
		r.sendFrame(f)
	}
	s.pending = nil
	end := wire.EncodeMatchEnd(wire.MatchEnd{Winner: r.world.Winner, Score: r.world.Score})
	for _, sp := range s.list {
		for range 3 { // datagram transports may drop one
			_ = sp.conn.Send(end)
		}
		_ = sp.conn.Close()
	}
	s.list = nil
	for {
		select {
		case c := <-s.joins:
			_ = c.Close()
		default:
			return
		}
	}
}
