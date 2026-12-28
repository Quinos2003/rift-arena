// Package ws is the WebSocket transport. WebSocket is reliable and ordered,
// so loss shows up as latency; the protocol above it does not rely on that.
package ws

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

const (
	readLimit = 4 << 10
	sendQueue = 256
	recvQueue = 256

	flushTimeout = 2 * time.Second
)

// Server is an http.Handler that upgrades requests and hands the resulting
// connections to Accept.
type Server struct {
	// MaxConns caps concurrently open sockets; extra upgrades get 503.
	MaxConns int64
	// MsgRate and MsgBurst bound inbound messages per connection (token
	// bucket); a client that exceeds them is disconnected.
	MsgRate  float64
	MsgBurst float64

	conns   chan ports.Conn
	opts    *websocket.AcceptOptions
	n       atomic.Int64
	open    atomic.Int64
	log     *slog.Logger
	baseCtx context.Context
}

var _ ports.Transport = (*Server)(nil)

// NewServer creates a transport. originPatterns lists extra allowed Origin
// hosts (for a dev server on another port); same-origin is always allowed.
func NewServer(ctx context.Context, log *slog.Logger, originPatterns []string) *Server {
	return &Server{
		MaxConns: 1000,
		MsgRate:  240, // 4 per tick: inputs at 60 Hz plus pings, with slack
		MsgBurst: 120,
		conns:    make(chan ports.Conn, 64),
		opts:     &websocket.AcceptOptions{OriginPatterns: originPatterns},
		log:      log,
		baseCtx:  ctx,
	}
}

func (s *Server) Accept(ctx context.Context) (ports.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.open.Add(1) > s.MaxConns {
		s.open.Add(-1)
		http.Error(w, "server full", http.StatusServiceUnavailable)
		return
	}
	defer s.open.Add(-1)
	wc, err := websocket.Accept(w, r, s.opts)
	if err != nil {
		s.log.Warn("ws accept", "err", err)
		return
	}
	wc.SetReadLimit(readLimit)
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ctx, cancel := context.WithCancel(s.baseCtx)
	c := &conn{
		id:     "ws" + strconv.FormatInt(s.n.Add(1), 10),
		wc:     wc,
		out:    make(chan []byte, sendQueue),
		in:     make(chan []byte, recvQueue),
		remote: host,
		bucket: tokenBucket{rate: s.MsgRate, burst: s.MsgBurst, tokens: s.MsgBurst, last: time.Now()},
		quit:   make(chan struct{}),
		ctx:    ctx,
		cancel: cancel,
	}
	select {
	case s.conns <- c:
	case <-ctx.Done():
		wc.CloseNow()
		cancel()
		return
	}
	go c.writeLoop()
	c.readLoop() // blocks until the socket dies
}

type conn struct {
	id     string
	remote string
	bucket tokenBucket
	wc     *websocket.Conn
	out    chan []byte
	in     chan []byte
	quit   chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func (c *conn) ID() string { return c.id }

// RemoteAddr is the peer IP, used for per-address limits.
func (c *conn) RemoteAddr() string  { return c.remote }
func (c *conn) Recv() <-chan []byte { return c.in }

// Send never blocks: if the socket is backed up the message is dropped,
// matching datagram semantics.
func (c *conn) Send(msg []byte) error {
	select {
	case <-c.quit:
		return ports.ErrClosed
	default:
	}
	if c.ctx.Err() != nil {
		return ports.ErrClosed
	}
	select {
	case c.out <- msg:
	default:
	}
	return nil
}

// Close flushes queued messages (bounded by flushTimeout) and then performs
// the close handshake, so a final message such as MatchEnd is delivered.
func (c *conn) Close() error {
	c.once.Do(func() { close(c.quit) })
	return nil
}

func (c *conn) readLoop() {
	defer close(c.in)
	defer c.cancel()
	for {
		typ, b, err := c.wc.Read(c.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		if !c.bucket.take(time.Now()) {
			_ = c.wc.Close(websocket.StatusPolicyViolation, "rate limit")
			return
		}
		select {
		case c.in <- b:
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *conn) writeLoop() {
	for {
		select {
		case <-c.ctx.Done():
			c.wc.CloseNow()
			return
		case <-c.quit:
			c.flush()
			return
		case b := <-c.out:
			if err := c.wc.Write(c.ctx, websocket.MessageBinary, b); err != nil {
				c.cancel()
				c.wc.CloseNow()
				return
			}
		}
	}
}

// tokenBucket is a per-connection message limiter, touched only by the
// connection's read loop.
type tokenBucket struct {
	rate, burst, tokens float64
	last                time.Time
}

func (b *tokenBucket) take(now time.Time) bool {
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (c *conn) flush() {
	ctx, cancel := context.WithTimeout(c.ctx, flushTimeout)
	defer cancel()
	for {
		select {
		case b := <-c.out:
			if err := c.wc.Write(ctx, websocket.MessageBinary, b); err != nil {
				c.cancel()
				c.wc.CloseNow()
				return
			}
		default:
			_ = c.wc.Close(websocket.StatusNormalClosure, "")
			c.cancel()
			return
		}
	}
}
