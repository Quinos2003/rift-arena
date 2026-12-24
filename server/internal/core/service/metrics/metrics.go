// Package metrics aggregates server-wide tick timing and bandwidth from all
// running rooms. It is lock-free and safe for concurrent use.
package metrics

import (
	"sync/atomic"
	"time"
)

// BucketBounds are the upper bounds of the tick-time histogram buckets; the
// last bucket is everything slower.
var BucketBounds = []time.Duration{
	100 * time.Microsecond, 250 * time.Microsecond, 500 * time.Microsecond,
	time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond, 8 * time.Millisecond,
	16 * time.Millisecond,
}

// Recorder collects metrics. The zero value is ready to use.
type Recorder struct {
	rooms     atomic.Int64
	matches   atomic.Int64
	ticks     atomic.Int64
	tickNanos atomic.Int64
	maxNanos  atomic.Int64
	buckets   [9]atomic.Int64
	bytes     atomic.Int64
	messages  atomic.Int64
}

// RoomStarted and RoomEnded track running rooms.
func (r *Recorder) RoomStarted() { r.rooms.Add(1); r.matches.Add(1) }
func (r *Recorder) RoomEnded()   { r.rooms.Add(-1) }

// ObserveTick records how long one simulation tick took.
func (r *Recorder) ObserveTick(d time.Duration) {
	r.ticks.Add(1)
	n := int64(d)
	r.tickNanos.Add(n)
	for {
		cur := r.maxNanos.Load()
		if n <= cur || r.maxNanos.CompareAndSwap(cur, n) {
			break
		}
	}
	i := len(BucketBounds)
	for k, b := range BucketBounds {
		if d <= b {
			i = k
			break
		}
	}
	r.buckets[i].Add(1)
}

// ObserveSend records one outbound message.
func (r *Recorder) ObserveSend(bytes int) {
	r.messages.Add(1)
	r.bytes.Add(int64(bytes))
}

// Snapshot is a point-in-time view, JSON-friendly.
type Snapshot struct {
	RoomsRunning   int64   `json:"roomsRunning"`
	MatchesStarted int64   `json:"matchesStarted"`
	Ticks          int64   `json:"ticks"`
	TickMeanMicros float64 `json:"tickMeanMicros"`
	TickP50Micros  int64   `json:"tickP50Micros"` // bucket upper bound
	TickP99Micros  int64   `json:"tickP99Micros"` // bucket upper bound, -1 if beyond the last
	TickMaxMicros  int64   `json:"tickMaxMicros"`
	BytesSent      int64   `json:"bytesSent"`
	MessagesSent   int64   `json:"messagesSent"`
	Buckets        []int64 `json:"buckets"`
}

// Snapshot reads the counters.
func (r *Recorder) Snapshot() Snapshot {
	s := Snapshot{
		RoomsRunning: r.rooms.Load(), MatchesStarted: r.matches.Load(), Ticks: r.ticks.Load(),
		TickMaxMicros: r.maxNanos.Load() / 1000, BytesSent: r.bytes.Load(), MessagesSent: r.messages.Load(),
	}
	if s.Ticks > 0 {
		s.TickMeanMicros = float64(r.tickNanos.Load()) / float64(s.Ticks) / 1000
	}
	var counts []int64
	for i := range r.buckets {
		counts = append(counts, r.buckets[i].Load())
	}
	s.Buckets = counts
	s.TickP50Micros = quantile(counts, s.Ticks, 0.50)
	s.TickP99Micros = quantile(counts, s.Ticks, 0.99)
	return s
}

func quantile(counts []int64, total int64, q float64) int64 {
	if total == 0 {
		return 0
	}
	want := int64(float64(total)*q + 0.5)
	var seen int64
	for i, c := range counts {
		seen += c
		if seen >= want {
			if i == len(BucketBounds) {
				return -1
			}
			return BucketBounds[i].Microseconds()
		}
	}
	return -1
}
