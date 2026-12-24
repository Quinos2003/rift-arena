package main

import (
	"context"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/service/metrics"
)

// A short real-time run: two full 8v8 rooms must hold 60 Hz and stream
// snapshots to every bot.
func TestShortLoadRun(t *testing.T) {
	if testing.Short() {
		t.Skip("real-time load test")
	}
	rec := &metrics.Recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func(i int) { done <- runRoom(ctx, i, 16, "foundry", rec) }(i)
	}
	<-done
	<-done
	s := rec.Snapshot()
	if s.Ticks < 2*100 { // 2 rooms x 2 s x 60 Hz = 240, allow scheduler slack
		t.Fatalf("only %d ticks in 2s across 2 rooms", s.Ticks)
	}
	if s.BytesSent == 0 || s.MessagesSent < 2*16*50 {
		t.Fatalf("too few snapshots: %+v", s)
	}
	if s.RoomsRunning != 0 {
		t.Fatalf("rooms not released: %d", s.RoomsRunning)
	}
	t.Logf("ticks %d, mean %.0f us, p99 <= %d us, %d B sent", s.Ticks, s.TickMeanMicros, s.TickP99Micros, s.BytesSent)
}
