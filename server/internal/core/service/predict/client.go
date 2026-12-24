// Package predict is the reference netcode client: client-side prediction,
// server reconciliation and entity interpolation. The browser client in
// client/src mirrors it; Go bots and the latency tests use this one.
package predict

import (
	"math"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
)

// Tuning constants.
const (
	SnapshotBuffer  = 64 // decoded snapshots kept for delta bases and interpolation
	MaxPending      = wire.MaxInputsPerPacket
	DefaultInterp   = 6.0 // ticks (100 ms) behind the newest snapshot
	maxClockLeadTks = 12.0
)

// Client holds one player's view of the match.
type Client struct {
	Self   uint16
	Team   uint8
	Arena  *domain.Arena
	Roster []domain.RosterEntry

	// Prediction state.
	seq     uint32
	pending []domain.Input
	predAt  map[uint32]domain.Vec // predicted position after each pending seq
	Pos     domain.Vec
	Alive   bool

	// Replication state.
	snaps   [SnapshotBuffer]*domain.Snapshot
	Latest  *domain.Snapshot
	ackTick uint32

	// Clock: estimated current server tick (fractional) and render delay.
	ServerTick  float64
	InterpDelay float64

	// Counters.
	Mispredictions int
	Reconciles     int
	MissingBase    int
	Events         []domain.Event
}

// New creates a client from a Welcome.
func New(w wire.Welcome) *Client {
	return &Client{
		Self: w.PlayerID, Team: w.Team, Arena: w.Arena, Roster: w.Roster,
		predAt: map[uint32]domain.Vec{}, ServerTick: float64(w.Tick), InterpDelay: DefaultInterp,
	}
}

// Advance moves the client's server-clock estimate forward by dt seconds.
func (c *Client) Advance(dtSeconds float64) {
	c.ServerTick += dtSeconds * domain.TickRate
}

// RenderTime is the server time remote entities are drawn at.
func (c *Client) RenderTime() float64 {
	t := c.ServerTick - c.InterpDelay
	if t < 0 {
		return 0
	}
	return t
}

func (c *Client) lookup(tick uint32) *domain.Snapshot {
	s := c.snaps[tick%SnapshotBuffer]
	if s != nil && s.Tick == tick {
		return s
	}
	return nil
}

// HandleSnapshot decodes, stores and reconciles one snapshot message.
func (c *Client) HandleSnapshot(b []byte) error {
	m, err := wire.DecodeSnapshot(b, c.lookup)
	if err != nil {
		if err == wire.ErrMissingBase {
			c.MissingBase++
		}
		return err
	}
	s := m.Snap
	if c.Latest != nil && s.Tick <= c.Latest.Tick {
		return nil // late or duplicate; reordering is expected on datagrams
	}
	c.snaps[s.Tick%SnapshotBuffer] = s
	c.Latest = s
	c.ackTick = s.Tick
	c.Events = append(c.Events, m.Events...)

	// Keep the clock estimate near the newest snapshot.
	if st := float64(s.Tick); st > c.ServerTick || c.ServerTick-st > maxClockLeadTks {
		c.ServerTick = st
	}
	c.reconcile(m.LastInputSeq, s)
	return nil
}

// reconcile resets to the server's state of our player and replays every
// input the server has not yet applied.
func (c *Client) reconcile(lastSeq uint32, s *domain.Snapshot) {
	e := s.Entity(c.Self)
	if e == nil {
		return
	}
	auth := domain.Vec{X: e.X, Y: e.Y}
	alive := e.Flags&domain.FlagAlive != 0
	if want, ok := c.predAt[lastSeq]; ok && alive && want != auth {
		c.Mispredictions++
	}
	keep := c.pending[:0]
	for _, in := range c.pending {
		if in.Seq > lastSeq {
			keep = append(keep, in)
		} else {
			delete(c.predAt, in.Seq)
		}
	}
	c.pending = keep
	c.Reconciles++
	c.Pos, c.Alive = auth, alive
	for _, in := range c.pending {
		if c.Alive {
			c.Pos = c.Arena.Move(c.Pos, in.Buttons)
		}
		c.predAt[in.Seq] = c.Pos
	}
}

// Step samples one input, predicts it locally and queues it for sending.
func (c *Client) Step(buttons uint8, aim uint16) domain.Input {
	c.seq++
	rt := c.RenderTime()
	vt := math.Floor(rt)
	in := domain.Input{
		Seq: c.seq, Buttons: buttons, Aim: aim,
		ViewTick: uint32(vt), ViewFrac: uint8((rt - vt) * 256),
	}
	if c.Alive {
		c.Pos = c.Arena.Move(c.Pos, buttons)
	}
	c.predAt[in.Seq] = c.Pos
	c.pending = append(c.pending, in)
	if len(c.pending) > MaxPending {
		drop := c.pending[0]
		delete(c.predAt, drop.Seq)
		c.pending = c.pending[1:]
	}
	return in
}

// InputPacket encodes every pending input plus the snapshot ack.
func (c *Client) InputPacket() []byte {
	return wire.EncodeInput(wire.InputMsg{AckTick: c.ackTick, Inputs: c.pending})
}

// Pending reports how many inputs await acknowledgement.
func (c *Client) Pending() int { return len(c.pending) }

// Interpolated returns where entity id is drawn at render time t, by linear
// interpolation between the two buffered snapshots that bracket t.
func (c *Client) Interpolated(id uint16, t float64) (domain.Vec, bool) {
	p, _, ok := c.InterpolatedState(id, t)
	return p, ok
}

// InterpolatedState is Interpolated plus whether the entity was alive in both
// bracketing snapshots, i.e. whether the server will consider it hittable
// at that view time.
func (c *Client) InterpolatedState(id uint16, t float64) (domain.Vec, bool, bool) {
	var before, after *domain.Snapshot
	for _, s := range c.snaps {
		if s == nil || s.Entity(id) == nil {
			continue
		}
		st := float64(s.Tick)
		if st <= t && (before == nil || s.Tick > before.Tick) {
			before = s
		}
		if st >= t && (after == nil || s.Tick < after.Tick) {
			after = s
		}
	}
	alive := func(e *domain.EntityState) bool { return e.Flags&domain.FlagAlive != 0 }
	switch {
	case before == nil && after == nil:
		return domain.Vec{}, false, false
	case before == nil:
		e := after.Entity(id)
		return domain.Vec{X: e.X, Y: e.Y}, alive(e), true
	case after == nil || after.Tick == before.Tick:
		e := before.Entity(id)
		return domain.Vec{X: e.X, Y: e.Y}, alive(e), true
	}
	a, b := before.Entity(id), after.Entity(id)
	f := (t - float64(before.Tick)) / float64(after.Tick-before.Tick)
	return domain.Vec{
		X: int32(math.Round(float64(a.X) + float64(b.X-a.X)*f)),
		Y: int32(math.Round(float64(a.Y) + float64(b.Y-a.Y)*f)),
	}, alive(a) && alive(b), true
}
