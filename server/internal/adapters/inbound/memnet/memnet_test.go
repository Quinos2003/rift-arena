package memnet

import (
	"context"
	"errors"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

func TestPipeDeliversAndCloses(t *testing.T) {
	s, c := Pipe("t", 2)
	if err := c.Send([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	if got := string(<-s.Recv()); got != "hi" {
		t.Fatalf("got %q", got)
	}
	// Full buffer drops instead of blocking.
	for i := 0; i < 5; i++ {
		_ = s.Send([]byte{byte(i)})
	}
	if len(c.Recv()) != 2 {
		t.Fatalf("want 2 buffered, got %d", len(c.Recv()))
	}
	_ = c.Close()
	if err := s.Send([]byte("x")); !errors.Is(err, ports.ErrClosed) {
		t.Fatalf("want ErrClosed, got %v", err)
	}
	for range s.Recv() {
	}
}

func TestListenerAcceptsDialedConns(t *testing.T) {
	l := NewListener(4)
	c := l.Dial()
	s, err := l.Accept(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Send([]byte{1})
	if got := <-c.Recv(); got[0] != 1 {
		t.Fatal("wrong payload")
	}
}
