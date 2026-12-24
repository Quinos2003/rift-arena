// Package game runs one authoritative match: it drains client inputs, steps
// the world at 60 Hz, records the replay and sends delta snapshots.
package game

import (
	"context"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// TickDuration is the length of one simulation step.
const TickDuration = time.Second / domain.TickRate

// Config tunes the room.
type Config struct {
	SnapshotEvery  int // send a snapshot every N ticks (2 = 30 Hz)
	MaxQueued      int // per-player input queue cap
	CatchUpAt      int // queue length above which 2 inputs are applied per tick
	MaxEvents      int // per-client pending event cap between snapshots
	MaxMsgsPerTick int // messages read per connection per tick; the rest wait
	MaxSeqGap      int // inputs further than this ahead of the last queued seq are rejected
	ReconnectGrace int // ticks the match keeps running with nobody connected
	MaxSpectators  int // watchers per room
	SpectatorDelay int // ticks spectators lag behind the live match
}

// DefaultConfig is used by the server binary.
func DefaultConfig() Config {
	return Config{SnapshotEvery: 2, MaxQueued: 32, CatchUpAt: 4, MaxEvents: 64, MaxMsgsPerTick: 8, MaxSeqGap: 64, ReconnectGrace: 20 * domain.TickRate,
		MaxSpectators: 8, SpectatorDelay: 3 * domain.TickRate}
}

// Seat is a player assigned to the room by matchmaking.
type Seat struct {
	ID    uint16
	Team  uint8
	Name  string
	Token string
	Conn  ports.Conn
}

type client struct {
	Seat
	queue      []domain.Input
	lastQueued uint32
	ackTick    uint32
	events     []domain.Event
	connected  bool
	heard      bool // received anything on the current connection
}

// Stats are per-client counters for observability and tests.
type Stats struct {
	SnapshotsSent  int
	DeltaSnapshots int
	BytesSent      int
	InputsApplied  int
	DupInputs      int
	DroppedInputs  int
	RejectedInputs int
	Rejoins        int
}

// Probe receives per-tick timing and per-message bandwidth; see
// service/metrics.Recorder. A nil Probe is ignored.
type Probe interface {
	ObserveTick(d time.Duration)
	ObserveSend(bytes int)
}

// Room is one running match. All methods must be called from one goroutine.
type Room struct {
	ID      string
	cfg     Config
	world   *domain.World
	rec     *domain.Recorder
	clients []*client
	snaps   [domain.HistoryTicks]*domain.Snapshot
	stats   map[uint16]*Stats
	early   bool

	arena     *domain.Arena
	roster    []domain.RosterEntry
	rejoins   chan rejoin
	probe     Probe
	goneSince uint32 // tick when the last client left; 0 while anyone is connected
	specs     spectators
}

type rejoin struct {
	token string
	conn  ports.Conn
}

// NewRoom creates the world, seats players and sends each a Welcome.
func NewRoom(id string, arena *domain.Arena, seats []Seat, seed uint64, cfg Config) *Room {
	roster := make([]domain.RosterEntry, len(seats))
	for i, s := range seats {
		roster[i] = domain.RosterEntry{ID: s.ID, Team: s.Team, Name: s.Name}
	}
	r := &Room{
		ID:    id,
		cfg:   cfg,
		world: domain.NewWorld(arena, roster, seed),
		rec:   domain.NewRecorder(id, arena, roster, seed),
		stats: map[uint16]*Stats{},
		arena: arena, roster: roster,
		rejoins: make(chan rejoin, 16),
	}
	r.specs.joins = make(chan ports.Conn, 16)
	for _, p := range r.world.Players { // sorted by id
		for _, s := range seats {
			if s.ID == p.ID {
				r.clients = append(r.clients, &client{Seat: s, connected: true})
				r.stats[s.ID] = &Stats{}
			}
		}
	}
	snap := r.world.Snapshot()
	r.snaps[0] = snap
	for _, c := range r.clients {
		r.welcome(c)
	}
	return r
}

func (r *Room) welcome(c *client) {
	_ = c.Conn.Send(wire.EncodeWelcome(wire.Welcome{
		PlayerID: c.ID, Team: c.Team, Tick: r.world.Tick,
		TickRate: domain.TickRate, SnapRate: uint8(domain.TickRate / r.cfg.SnapshotEvery),
		Arena: r.arena, Roster: r.roster, NextSeq: c.lastQueued + 1,
	}))
}

// Rejoin hands a reconnecting player's new connection to the room. It is
// safe to call from any goroutine; the room adopts the connection at the
// start of its next tick. It reports false if the room is busy.
func (r *Room) Rejoin(token string, c ports.Conn) bool {
	select {
	case r.rejoins <- rejoin{token: token, conn: c}:
		return true
	default:
		return false
	}
}

// adoptRejoins swaps in reconnected players' connections. The seat keeps
// its world state; the client resumes from lastQueued+1 and receives a full
// snapshot because its ack resets.
func (r *Room) adoptRejoins() {
	for {
		select {
		case rj := <-r.rejoins:
			var seat *client
			for _, c := range r.clients {
				if c.Token == rj.token {
					seat = c
				}
			}
			if seat == nil {
				_ = rj.conn.Close()
				continue
			}
			if seat.connected && seat.Conn != rj.conn {
				_ = seat.Conn.Close()
			}
			seat.Conn, seat.connected, seat.heard = rj.conn, true, false
			seat.ackTick, seat.events = 0, nil
			r.stats[seat.ID].Rejoins++
			r.welcome(seat)
		default:
			return
		}
	}
}

// SetProbe attaches a metrics sink. Call before Run.
func (r *Room) SetProbe(p Probe) { r.probe = p }

// World exposes the simulation for tests and spectators. Do not mutate.
func (r *Room) World() *domain.World { return r.world }

// Stats returns counters for a player.
func (r *Room) Stats(id uint16) Stats { return *r.stats[id] }

// Tick runs one simulation step: drain, apply, record, replicate.
func (r *Room) Tick() {
	if r.world.Over {
		return
	}
	r.adoptRejoins()
	r.adoptSpectators()
	r.drain()
	r.drainSpectators()
	inputs := r.collect()
	r.world.Step(inputs)
	r.rec.Record(r.world, inputs)
	snap := r.world.Snapshot()
	r.snaps[snap.Tick%domain.HistoryTicks] = snap
	for _, c := range r.clients {
		c.events = append(c.events, r.world.Events...)
		if over := len(c.events) - r.cfg.MaxEvents; over > 0 {
			c.events = c.events[over:]
		}
	}
	if snap.Tick%welcomeResendTicks == 0 {
		for _, c := range r.clients {
			if c.connected && !c.heard {
				r.welcome(c)
			}
		}
	}
	snapTick := snap.Tick%uint32(r.cfg.SnapshotEvery) == 0 || r.world.Over
	if snapTick {
		r.broadcast(snap)
	}
	r.replicateSpectators(snap, snapTick)
	if r.world.Over {
		r.endSpectators()
	}
}

// validButtons are the input bits the simulation understands; anything else
// a client sets is cleared before it reaches the world or the replay.
const validButtons = domain.BtnUp | domain.BtnDown | domain.BtnLeft | domain.BtnRight | domain.BtnFire | domain.BtnWeaponMask

// drain reads waiting messages without blocking, at most MaxMsgsPerTick per
// connection so one flooding client cannot stall the tick.
func (r *Room) drain() {
	for _, c := range r.clients {
		for n := 0; c.connected && n < r.cfg.MaxMsgsPerTick; n++ {
			select {
			case b, ok := <-c.Conn.Recv():
				if !ok {
					c.connected = false
					continue
				}
				r.handle(c, b)
				continue
			default:
			}
			n = r.cfg.MaxMsgsPerTick
		}
	}
}

// welcomeResendTicks is how often Welcome is repeated to a connection that
// has not spoken yet; on datagram transports the first one may be lost.
const welcomeResendTicks = 30

func (r *Room) handle(c *client, b []byte) {
	c.heard = true
	switch wire.Type(b) {
	case wire.MsgInput:
		m, err := wire.DecodeInput(b)
		if err != nil {
			return
		}
		// Only ack ticks we actually produced; a client cannot claim the future.
		if m.AckTick > c.ackTick && m.AckTick <= r.world.Tick {
			c.ackTick = m.AckTick
		}
		st := r.stats[c.ID]
		// Seqs must move forward by plausible steps; a jump far ahead would
		// make every later honest input look like a duplicate.
		if n := len(m.Inputs); n > 0 && m.Inputs[n-1].Seq > c.lastQueued+uint32(r.cfg.MaxSeqGap) {
			st.RejectedInputs += n
			return
		}
		for _, in := range m.Inputs {
			in.Buttons &= validButtons
			if in.Seq <= c.lastQueued {
				st.DupInputs++
				continue
			}
			if len(c.queue) >= r.cfg.MaxQueued {
				st.DroppedInputs++
				continue
			}
			c.queue = append(c.queue, in)
			c.lastQueued = in.Seq
		}
	case wire.MsgPing:
		if ts, err := wire.DecodeTimestamp(b); err == nil {
			_ = c.Conn.Send(wire.EncodePong(ts))
		}
	}
}

// collect pops this tick's inputs: one per player, two when a player's queue
// has backed up after a stall.
func (r *Room) collect() []domain.PlayerInputs {
	var out []domain.PlayerInputs
	for _, c := range r.clients {
		if len(c.queue) == 0 {
			continue
		}
		n := 1
		if len(c.queue) > r.cfg.CatchUpAt {
			n = 2
		}
		take := append([]domain.Input(nil), c.queue[:n]...)
		c.queue = c.queue[n:]
		r.stats[c.ID].InputsApplied += n
		out = append(out, domain.PlayerInputs{ID: c.ID, Inputs: take})
	}
	return out
}

// baseFor returns the newest snapshot this client has acknowledged, if the
// server still holds it.
func (r *Room) baseFor(c *client, now uint32) *domain.Snapshot {
	if c.ackTick == 0 || now-c.ackTick >= domain.HistoryTicks {
		return nil
	}
	b := r.snaps[c.ackTick%domain.HistoryTicks]
	if b == nil || b.Tick != c.ackTick {
		return nil
	}
	return b
}

func (r *Room) broadcast(snap *domain.Snapshot) {
	for _, c := range r.clients {
		if !c.connected {
			continue
		}
		base := r.baseFor(c, snap.Tick)
		msg := wire.EncodeSnapshot(wire.SnapshotMsg{
			LastInputSeq: r.world.Player(c.ID).LastSeq,
			Snap:         snap,
			Events:       c.events,
		}, base)
		c.events = nil
		st := r.stats[c.ID]
		st.SnapshotsSent++
		st.BytesSent += len(msg)
		if base != nil {
			st.DeltaSnapshots++
		}
		_ = c.Conn.Send(msg)
		if r.probe != nil {
			r.probe.ObserveSend(len(msg))
		}
	}
}

func (r *Room) anyConnectedSeat(id uint16) bool {
	for _, c := range r.clients {
		if c.ID == id {
			return c.connected
		}
	}
	return false
}

func (r *Room) anyConnected() bool {
	for _, c := range r.clients {
		if c.connected {
			return true
		}
	}
	return false
}

// PlayerResult is one player's line in the final scoreboard.
type PlayerResult struct {
	Seat
	Kills, Deaths uint16
	Left          bool // not connected when the match ended
}

// Result is the outcome of a finished match.
type Result struct {
	MatchID    string
	Winner     int8
	Score      [2]uint16
	Players    []PlayerResult
	Replay     *domain.Replay
	EndedEarly bool
}

// Abandon ends the match now, deciding on the current score.
func (r *Room) Abandon() {
	if !r.world.Over {
		r.world.End()
		r.early = true
	}
	r.endSpectators()
}

// Over reports whether the match has finished.
func (r *Room) Over() bool { return r.world.Over }

// Result seals the replay and returns the outcome. Call once, after Over.
func (r *Room) Result() Result {
	res := Result{
		MatchID: r.ID, Winner: r.world.Winner, Score: r.world.Score,
		Replay: r.rec.Finish(r.world, r.early), EndedEarly: r.early,
	}
	for _, c := range r.clients {
		p := r.world.Player(c.ID)
		res.Players = append(res.Players, PlayerResult{Seat: c.Seat, Kills: p.Kills, Deaths: p.Deaths, Left: !c.connected})
	}
	return res
}

// Run drives the room on clock until the match ends, ctx is cancelled or
// every client has been gone for ReconnectGrace ticks. It catches up on missed ticks (up to 4 at once) so
// the simulation tracks wall time at exactly 60 Hz.
func (r *Room) Run(ctx context.Context, clock ports.Clock) Result {
	t := clock.NewTicker(TickDuration)
	defer t.Stop()
	start := clock.Now()
	for !r.world.Over {
		select {
		case <-ctx.Done():
			r.Abandon()
		case now := <-t.C():
			target := uint32(now.Sub(start) / TickDuration)
			for steps := 0; r.world.Tick < target && steps < 4 && !r.world.Over; steps++ {
				began := clock.Now()
				r.Tick()
				if r.probe != nil {
					r.probe.ObserveTick(clock.Now().Sub(began))
				}
			}
			if target > 4 && r.world.Tick < target-4 {
				start = now.Add(-time.Duration(r.world.Tick) * TickDuration) // drop the backlog
			}
			if r.anyConnected() {
				r.goneSince = 0
				continue
			}
			if r.goneSince == 0 {
				r.goneSince = max(r.world.Tick, 1)
			}
			if int(r.world.Tick-r.goneSince) >= r.cfg.ReconnectGrace {
				r.Abandon()
			}
		}
	}
	return r.Result()
}
