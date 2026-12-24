package metrics

import (
	"sync"
	"testing"
	"time"
)

func TestRecorderAggregatesConcurrently(t *testing.T) {
	var r Recorder
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.RoomStarted()
			for i := 0; i < 1000; i++ {
				r.ObserveTick(200 * time.Microsecond)
				r.ObserveSend(30)
			}
			r.ObserveTick(3 * time.Millisecond)
		}()
	}
	wg.Wait()
	r.RoomEnded()
	s := r.Snapshot()
	if s.Ticks != 8008 || s.BytesSent != 8*1000*30 || s.RoomsRunning != 7 || s.MatchesStarted != 8 {
		t.Fatalf("snapshot %+v", s)
	}
	if s.TickP50Micros != 250 || s.TickMaxMicros != 3000 {
		t.Fatalf("p50 %d max %d", s.TickP50Micros, s.TickMaxMicros)
	}
	if s.TickP99Micros != 250 {
		t.Fatalf("p99 %d (8 slow ticks of 8008 are under 1%%)", s.TickP99Micros)
	}
}

func TestSlowTicksLandInTheOverflowBucket(t *testing.T) {
	var r Recorder
	for i := 0; i < 10; i++ {
		r.ObserveTick(50 * time.Millisecond)
	}
	if s := r.Snapshot(); s.TickP99Micros != -1 || s.Buckets[len(BucketBounds)] != 10 {
		t.Fatalf("snapshot %+v", s)
	}
}
