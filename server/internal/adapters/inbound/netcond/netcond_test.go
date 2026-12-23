package netcond

import (
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
)

var t0 = time.Unix(1000, 0)

func TestLatencyDelaysBothDirections(t *testing.T) {
	s, c := memnet.Pipe("x", 64)
	cs := Wrap(s, Config{Up: Profile{Latency: 50 * time.Millisecond}, Down: Profile{Latency: 30 * time.Millisecond}}, t0)

	_ = c.Send([]byte("up"))
	cs.Pump(t0) // the conditioner timestamps arrivals when it pumps
	cs.Pump(t0.Add(49 * time.Millisecond))
	if len(cs.Recv()) != 0 {
		t.Fatal("delivered before latency elapsed")
	}
	cs.Pump(t0.Add(50 * time.Millisecond))
	if string(<-cs.Recv()) != "up" {
		t.Fatal("upstream not delivered")
	}

	_ = cs.Send([]byte("down"))
	cs.Pump(t0.Add(79 * time.Millisecond))
	if len(c.Recv()) != 0 {
		t.Fatal("downstream early")
	}
	cs.Pump(t0.Add(80 * time.Millisecond))
	if string(<-c.Recv()) != "down" {
		t.Fatal("downstream not delivered")
	}
}

func TestLossRateIsApproximatelyConfigured(t *testing.T) {
	s, c := memnet.Pipe("x", 4096)
	cs := Wrap(s, Config{Down: Profile{Loss: 0.2}, Seed: 7}, t0)
	for i := 0; i < 2000; i++ {
		_ = cs.Send([]byte{1})
	}
	cs.Pump(t0)
	got := len(c.Recv())
	if got < 1500 || got > 1700 {
		t.Fatalf("expected ~1600 delivered, got %d", got)
	}
}

func TestJitterReordersUnlessOrdered(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		s, c := memnet.Pipe("x", 1024)
		cs := Wrap(s, Config{Down: Profile{Latency: 40 * time.Millisecond, Jitter: 30 * time.Millisecond, Ordered: ordered}, Seed: 3}, t0)
		for i := 0; i < 200; i++ {
			cs.Pump(t0.Add(time.Duration(i) * time.Millisecond))
			_ = cs.Send([]byte{byte(i)})
		}
		cs.Pump(t0.Add(time.Second))
		prev, reordered := -1, false
		for len(c.Recv()) > 0 {
			v := int((<-c.Recv())[0])
			if v < prev {
				reordered = true
			}
			prev = v
		}
		if reordered == ordered {
			t.Fatalf("ordered=%v but reordered=%v", ordered, reordered)
		}
	}
}

func TestRecvClosesAfterInnerCloses(t *testing.T) {
	s, c := memnet.Pipe("x", 8)
	cs := Wrap(s, Config{}, t0)
	_ = c.Close()
	cs.Pump(t0)
	if _, ok := <-cs.Recv(); ok {
		t.Fatal("recv should be closed")
	}
}
