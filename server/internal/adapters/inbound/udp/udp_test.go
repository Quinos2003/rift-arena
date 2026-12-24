package udp

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func listen(t *testing.T, opt Options) (*Server, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s, err := Listen(ctx, "127.0.0.1:0", slog.New(slog.NewTextHandler(io.Discard, nil)), opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	return s, cancel
}

func recvTimeout(t *testing.T, ch <-chan []byte) []byte {
	t.Helper()
	select {
	case b, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return b
	case <-time.After(2 * time.Second):
		t.Fatal("timeout")
	}
	return nil
}

func TestCookieHandshakeThenRoundTrip(t *testing.T) {
	s, _ := listen(t, Options{})
	c, err := Dial(s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Send([]byte{0x01, 0x02}); err != nil { // dropped, challenged, re-sent
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sc, err := s.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := recvTimeout(t, sc.Recv()); len(got) != 2 || got[0] != 0x01 {
		t.Fatalf("server got %v", got)
	}
	if a, ok := sc.(interface{ RemoteAddr() string }); !ok || a.RemoteAddr() != "127.0.0.1" {
		t.Fatal("peer address not exposed")
	}
	_ = sc.Send([]byte{0x04, 9})
	if got := recvTimeout(t, c.Recv()); got[0] != 0x04 {
		t.Fatalf("client got %v", got)
	}
}

// A spoofed or cookieless sender gets one small challenge and no session.
func TestNoSessionWithoutValidCookie(t *testing.T) {
	s, _ := listen(t, Options{})
	raw, err := net.DialUDP("udp", nil, s.Addr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	req := append(make([]byte, cookieLen), []byte("hello hello hello")...)
	req[0] = 0x42 // garbage cookie
	if _, err := raw.Write(req); err != nil {
		t.Fatal(err)
	}
	_ = raw.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := raw.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1+cookieLen || buf[0] != ctrlCookie || n > len(req) {
		t.Fatalf("challenge must be %d bytes and no larger than the request (%d), got %d", 1+cookieLen, len(req), n)
	}
	time.Sleep(50 * time.Millisecond)
	if s.Sessions() != 0 {
		t.Fatal("a session was opened without a valid cookie")
	}
	// Tiny datagrams are not answered at all.
	_, _ = raw.Write(make([]byte, cookieLen))
	_ = raw.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := raw.Read(buf); err == nil {
		t.Fatal("answered a datagram too small to carry a payload")
	}
}

func TestIdleSessionsCloseAndMaxSessionsHolds(t *testing.T) {
	s, _ := listen(t, Options{IdleTimeout: 300 * time.Millisecond, MaxSessions: 1})
	c1, _ := Dial(s.Addr().String())
	defer c1.Close()
	_ = c1.Send([]byte{1})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sc, err := s.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := Dial(s.Addr().String())
	defer c2.Close()
	_ = c2.Send([]byte{2})
	time.Sleep(100 * time.Millisecond)
	if s.Sessions() != 1 {
		t.Fatalf("sessions %d, cap 1", s.Sessions())
	}
	recvTimeout(t, sc.Recv())
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-sc.Recv():
			if !ok {
				return // idle timeout closed it
			}
		case <-deadline:
			t.Fatal("idle session never closed")
		}
	}
}

func TestFloodingSessionIsClosed(t *testing.T) {
	s, _ := listen(t, Options{MsgRate: 10, MsgBurst: 5})
	c, _ := Dial(s.Addr().String())
	defer c.Close()
	_ = c.Send([]byte{1})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sc, err := s.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		_ = c.Send([]byte{1})
	}
	got := 0
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-sc.Recv():
			if !ok {
				if got > 6 {
					t.Fatalf("limiter let %d through with burst 5", got)
				}
				return
			}
			got++
		case <-deadline:
			t.Fatal("flooding session not closed")
		}
	}
}
