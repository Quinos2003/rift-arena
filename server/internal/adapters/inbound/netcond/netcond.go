// Package netcond wraps a ports.Conn with simulated latency, jitter and
// packet loss in both directions. It is driven by Pump so tests can advance
// a virtual clock deterministically; Run pumps on wall time.
package netcond

import (
	"context"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Profile describes one direction of a link.
type Profile struct {
	Latency time.Duration // one-way base delay
	Jitter  time.Duration // uniform +/- added to Latency
	Loss    float64       // drop probability in [0, 1]
	Ordered bool          // if true, jitter never reorders packets
}

// Config sets both directions and the seed for reproducible runs.
type Config struct {
	Up   Profile // client -> server (affects what Recv yields)
	Down Profile // server -> client (affects Send)
	Seed uint64
}

type packet struct {
	due time.Time
	seq uint64
	b   []byte
}

type queue struct {
	p     Profile
	items []packet
	last  time.Time
}

// Conn is a conditioned connection. It is safe for one goroutine to Send
// while another Pumps.
type Conn struct {
	inner ports.Conn
	mu    sync.Mutex
	rng   *rand.Rand
	seq   uint64
	up    queue
	down  queue
	in    chan []byte
	eof   bool
	done  bool
	now   time.Time

	// Stats for tests and debugging.
	Dropped, Delivered uint64
}

var _ ports.Conn = (*Conn)(nil)

// Wrap conditions inner. start is the initial virtual time.
func Wrap(inner ports.Conn, cfg Config, start time.Time) *Conn {
	return &Conn{
		inner: inner,
		rng:   rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
		up:    queue{p: cfg.Up},
		down:  queue{p: cfg.Down},
		in:    make(chan []byte, 1024),
		now:   start,
	}
}

func (c *Conn) ID() string          { return c.inner.ID() + "+cond" }
func (c *Conn) Recv() <-chan []byte { return c.in }
func (c *Conn) Close() error        { return c.inner.Close() }

// Send schedules msg for delivery to the peer after the Down profile delay.
func (c *Conn) Send(msg []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return ports.ErrClosed
	}
	c.enqueue(&c.down, append([]byte(nil), msg...))
	return nil
}

func (c *Conn) enqueue(q *queue, b []byte) {
	if q.p.Loss > 0 && c.rng.Float64() < q.p.Loss {
		c.Dropped++
		return
	}
	d := q.p.Latency
	if q.p.Jitter > 0 {
		d += time.Duration(c.rng.Int64N(int64(2*q.p.Jitter)+1)) - q.p.Jitter
	}
	if d < 0 {
		d = 0
	}
	due := c.now.Add(d)
	if q.p.Ordered && due.Before(q.last) {
		due = q.last
	}
	q.last = due
	c.seq++
	q.items = append(q.items, packet{due: due, seq: c.seq, b: b})
}

func takeDue(q *queue, now time.Time) []packet {
	sort.Slice(q.items, func(i, j int) bool {
		if q.items[i].due.Equal(q.items[j].due) {
			return q.items[i].seq < q.items[j].seq
		}
		return q.items[i].due.Before(q.items[j].due)
	})
	n := 0
	for n < len(q.items) && !q.items[n].due.After(now) {
		n++
	}
	out := q.items[:n:n]
	q.items = q.items[n:]
	return out
}

// Pump advances virtual time to now: it pulls everything the inner conn has
// received, and delivers every packet whose delay has elapsed.
func (c *Conn) Pump(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.After(c.now) {
		c.now = now
	}
	for !c.eof {
		select {
		case b, ok := <-c.inner.Recv():
			if !ok {
				c.eof = true
				continue
			}
			c.enqueue(&c.up, b)
			continue
		default:
		}
		break
	}
	for _, p := range takeDue(&c.up, c.now) {
		select {
		case c.in <- p.b:
			c.Delivered++
		default:
			c.Dropped++
		}
	}
	for _, p := range takeDue(&c.down, c.now) {
		if err := c.inner.Send(p.b); err == nil {
			c.Delivered++
		}
	}
	if c.eof && len(c.up.items) == 0 && !c.done {
		c.done = true
		close(c.in)
	}
}

// Run pumps on wall-clock time every interval until ctx ends or the
// connection closes.
func (c *Conn) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c.Pump(now)
			c.mu.Lock()
			done := c.done
			c.mu.Unlock()
			if done {
				return
			}
		}
	}
}
