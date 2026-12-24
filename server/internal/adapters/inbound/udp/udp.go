// Package udp is a datagram transport for native clients and bots.
//
// Every client datagram starts with a 16-byte address cookie,
// HMAC-SHA256(key, epoch || peer address) truncated. A datagram with a
// missing or stale cookie gets only a 17-byte challenge (0xFF || cookie)
// back, never game data. So a spoofed source address cannot open a session
// or make the server send traffic larger than what it received.
// Server-to-client datagrams are plain protocol messages, whose first byte
// is never 0xFF.
package udp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

const (
	cookieLen   = 16
	ctrlCookie  = 0xFF
	maxDatagram = 1400
	recvQueue   = 256
	cookieEpoch = 30 * time.Second
)

// Options tunes a Server. Zero fields take the defaults.
type Options struct {
	// MaxSessions caps concurrent sessions; new peers beyond it are ignored.
	MaxSessions int
	// IdleTimeout closes sessions that sent nothing for this long.
	IdleTimeout time.Duration
	// MsgRate and MsgBurst bound inbound datagrams per session.
	MsgRate, MsgBurst float64
}

func (o Options) withDefaults() Options {
	if o.MaxSessions == 0 {
		o.MaxSessions = 1000
	}
	if o.IdleTimeout == 0 {
		o.IdleTimeout = 15 * time.Second
	}
	if o.MsgRate == 0 {
		o.MsgRate = 240
	}
	if o.MsgBurst == 0 {
		o.MsgBurst = 120
	}
	return o
}

// Server accepts UDP sessions keyed by peer address.
type Server struct {
	opt   Options // immutable after Listen
	pc    net.PacketConn
	key   [32]byte
	log   *slog.Logger
	conns chan ports.Conn

	mu       sync.Mutex
	sessions map[string]*session
	closed   bool
}

var _ ports.Transport = (*Server)(nil)

// Listen binds addr (for example 127.0.0.1:7777, or fly-global-services:7777
// on Fly.io) and serves until ctx ends.
func Listen(ctx context.Context, addr string, log *slog.Logger, opt Options) (*Server, error) {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		opt: opt.withDefaults(),
		pc:  pc, log: log, conns: make(chan ports.Conn, 64), sessions: map[string]*session{},
	}
	if _, err := rand.Read(s.key[:]); err != nil {
		pc.Close()
		return nil, err
	}
	go s.readLoop()
	go s.janitor(ctx)
	go func() {
		<-ctx.Done()
		s.shutdown()
	}()
	return s, nil
}

// Addr is the bound address.
func (s *Server) Addr() net.Addr { return s.pc.LocalAddr() }

func (s *Server) Accept(ctx context.Context) (ports.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Server) cookie(addr string, epoch int64) []byte {
	m := hmac.New(sha256.New, s.key[:])
	var e [8]byte
	binary.LittleEndian.PutUint64(e[:], uint64(epoch))
	m.Write(e[:])
	m.Write([]byte(addr))
	return m.Sum(nil)[:cookieLen]
}

func (s *Server) validCookie(addr string, c []byte, now time.Time) bool {
	epoch := now.Unix() / int64(cookieEpoch/time.Second)
	return hmac.Equal(c, s.cookie(addr, epoch)) || hmac.Equal(c, s.cookie(addr, epoch-1))
}

func (s *Server) readLoop() {
	buf := make([]byte, maxDatagram+cookieLen)
	for {
		n, addr, err := s.pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n < cookieLen+1 {
			continue // too small to answer without amplifying
		}
		now := time.Now()
		key := addr.String()
		if !s.validCookie(key, buf[:cookieLen], now) {
			challenge := append([]byte{ctrlCookie}, s.cookie(key, now.Unix()/int64(cookieEpoch/time.Second))...)
			_, _ = s.pc.WriteTo(challenge, addr)
			continue
		}
		s.deliver(addr, append([]byte(nil), buf[cookieLen:n]...), now)
	}
}

func (s *Server) deliver(addr net.Addr, payload []byte, now time.Time) {
	key := addr.String()
	s.mu.Lock()
	ss, ok := s.sessions[key]
	if !ok {
		if s.closed || len(s.sessions) >= s.opt.MaxSessions {
			s.mu.Unlock()
			return
		}
		host, _, _ := net.SplitHostPort(key)
		ss = &session{srv: s, key: key, addr: addr, host: host, in: make(chan []byte, recvQueue),
			tokens: s.opt.MsgBurst, last: now}
		s.sessions[key] = ss
		select {
		case s.conns <- ss:
		default: // accept backlog full: drop the session
			delete(s.sessions, key)
			s.mu.Unlock()
			return
		}
	}
	ss.seen = now
	// Token bucket, under s.mu like the rest of the session bookkeeping.
	ss.tokens = min(s.opt.MsgBurst, ss.tokens+now.Sub(ss.last).Seconds()*s.opt.MsgRate)
	ss.last = now
	allowed := ss.tokens >= 1
	if allowed {
		ss.tokens--
	}
	s.mu.Unlock()
	if !allowed {
		ss.Close() // flooding peer
		return
	}
	if len(payload) == 0 {
		return // keepalive
	}
	ss.push(payload)
}

func (s *Server) janitor(ctx context.Context) {
	t := time.NewTicker(time.Second / 4)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.mu.Lock()
			var idle []*session
			for _, ss := range s.sessions {
				if now.Sub(ss.seen) > s.opt.IdleTimeout {
					idle = append(idle, ss)
				}
			}
			s.mu.Unlock()
			for _, ss := range idle {
				ss.Close()
			}
		}
	}
}

func (s *Server) shutdown() {
	s.mu.Lock()
	s.closed = true
	all := make([]*session, 0, len(s.sessions))
	for _, ss := range s.sessions {
		all = append(all, ss)
	}
	s.mu.Unlock()
	for _, ss := range all {
		ss.Close()
	}
	_ = s.pc.Close()
}

// Sessions reports the number of open sessions.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

type session struct {
	srv  *Server
	key  string
	addr net.Addr
	host string

	// guarded by srv.mu
	seen   time.Time
	tokens float64
	last   time.Time

	inMu   sync.Mutex
	in     chan []byte
	closed bool
}

func (c *session) ID() string          { return "udp:" + c.key }
func (c *session) RemoteAddr() string  { return c.host }
func (c *session) Recv() <-chan []byte { return c.in }

func (c *session) push(b []byte) {
	c.inMu.Lock()
	defer c.inMu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.in <- b:
	default: // receiver backed up: drop, like the network would
	}
}

func (c *session) Send(msg []byte) error {
	c.inMu.Lock()
	closed := c.closed
	c.inMu.Unlock()
	if closed {
		return ports.ErrClosed
	}
	_, err := c.srv.pc.WriteTo(msg, c.addr)
	return err
}

func (c *session) Close() error {
	c.srv.mu.Lock()
	if c.srv.sessions[c.key] == c {
		delete(c.srv.sessions, c.key)
	}
	c.srv.mu.Unlock()
	c.inMu.Lock()
	defer c.inMu.Unlock()
	if !c.closed {
		c.closed = true
		close(c.in)
	}
	return nil
}
