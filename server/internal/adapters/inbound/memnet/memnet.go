// Package memnet is an in-process transport for tests and bots.
package memnet

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

type pipe struct {
	mu     sync.Mutex
	closed bool
	a, b   chan []byte
}

// Conn is one end of an in-memory pipe. Sends never block; when the peer's
// buffer is full the message is dropped, like a datagram.
type Conn struct {
	id   string
	addr string
	p    *pipe
	in   chan []byte
	out  chan []byte
}

var _ ports.Conn = (*Conn)(nil)

// Pipe returns two connected ends with the given per-direction buffer.
func Pipe(id string, buf int) (*Conn, *Conn) {
	p := &pipe{a: make(chan []byte, buf), b: make(chan []byte, buf)}
	return &Conn{id: id + "/s", p: p, in: p.a, out: p.b}, &Conn{id: id + "/c", p: p, in: p.b, out: p.a}
}

func (c *Conn) ID() string { return c.id }

// RemoteAddr is the simulated peer IP (127.0.0.1 unless dialled with DialFrom).
func (c *Conn) RemoteAddr() string {
	if c.addr == "" {
		return "127.0.0.1"
	}
	return c.addr
}

func (c *Conn) Send(msg []byte) error {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	if c.p.closed {
		return ports.ErrClosed
	}
	select {
	case c.out <- append([]byte(nil), msg...):
	default:
	}
	return nil
}

func (c *Conn) Recv() <-chan []byte { return c.in }

// Close shuts both directions; the peer's Recv channel closes.
func (c *Conn) Close() error {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	if !c.p.closed {
		c.p.closed = true
		close(c.p.a)
		close(c.p.b)
	}
	return nil
}

// Listener is an in-memory ports.Transport.
type Listener struct {
	conns chan ports.Conn
	n     atomic.Int64
	buf   int
}

var _ ports.Transport = (*Listener)(nil)

// NewListener creates a listener whose pipes buffer buf messages.
func NewListener(buf int) *Listener {
	return &Listener{conns: make(chan ports.Conn, 64), buf: buf}
}

// Dial connects a new client and returns its end.
func (l *Listener) Dial() *Conn { return l.DialFrom("127.0.0.1") }

// DialFrom connects a client that appears to come from ip.
func (l *Listener) DialFrom(ip string) *Conn {
	s, c := Pipe("mem"+strconv.FormatInt(l.n.Add(1), 10), l.buf)
	s.addr = ip
	l.conns <- s
	return c
}

func (l *Listener) Accept(ctx context.Context) (ports.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
