package udp

import (
	"net"
	"sync"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Client is the dialling side of the transport, for bots and tests. It
// learns its cookie from the server's challenge and re-sends anything the
// server dropped while the cookie was unknown or stale.
type Client struct {
	conn *net.UDPConn
	in   chan []byte

	mu      sync.Mutex
	cookie  []byte
	pending [][]byte // sent before we had a valid cookie
	closed  bool
}

var _ ports.Conn = (*Client)(nil)

// Dial connects to a Server.
func Dial(addr string) (*Client, error) {
	ra, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	uc, err := net.DialUDP("udp", nil, ra)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: uc, in: make(chan []byte, recvQueue), cookie: make([]byte, cookieLen)}
	go c.readLoop()
	return c, nil
}

func (c *Client) ID() string          { return "udp-client:" + c.conn.LocalAddr().String() }
func (c *Client) Recv() <-chan []byte { return c.in }

func (c *Client) frame(payload []byte) []byte {
	return append(append(make([]byte, 0, cookieLen+len(payload)), c.cookie...), payload...)
}

// Send frames payload with the current cookie. Until the first challenge
// arrives the payload is also kept, and re-sent once the cookie is known.
func (c *Client) Send(payload []byte) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ports.ErrClosed
	}
	pkt := c.frame(payload)
	if allZero(c.cookie) {
		c.pending = append(c.pending, append([]byte(nil), payload...))
	}
	c.mu.Unlock()
	_, err := c.conn.Write(pkt)
	return err
}

func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

func (c *Client) readLoop() {
	defer close(c.in)
	buf := make([]byte, maxDatagram+cookieLen)
	for {
		n, err := c.conn.Read(buf)
		if err != nil {
			return
		}
		if n == 1+cookieLen && buf[0] == ctrlCookie {
			c.mu.Lock()
			c.cookie = append([]byte(nil), buf[1:n]...)
			resend := c.pending
			c.pending = nil
			c.mu.Unlock()
			for _, p := range resend {
				_ = c.Send(p)
			}
			continue
		}
		select {
		case c.in <- append([]byte(nil), buf[:n]...):
		default:
		}
	}
}

func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return c.conn.Close()
}
