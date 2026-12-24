package game

import (
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
)

// BenchmarkRoomTick16 measures one tick of a full 8v8 room, including
// draining inputs, the world step, replay recording and snapshot encoding.
func BenchmarkRoomTick16(b *testing.B) {
	var seats []Seat
	var conns []*fakeConn
	for i := 0; i < 16; i++ {
		c := newFakeConn()
		conns = append(conns, c)
		seats = append(seats, Seat{ID: uint16(i + 1), Team: uint8(i % 2), Conn: c})
	}
	r := NewRoom("bench", domain.DefaultArena(), seats, 1, DefaultConfig())
	rng := domain.NewRNG(1)
	seq := make([]uint32, 16)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for k, c := range conns {
			seq[k]++
			c.in <- wire.EncodeInput(wire.InputMsg{AckTick: r.World().Tick, Inputs: []domain.Input{{
				Seq: seq[k], Buttons: uint8(rng.Intn(32)), Aim: uint16(rng.Uint32()), ViewTick: r.World().Tick,
			}}})
			c.take()
		}
		r.Tick()
		if r.World().Over {
			b.StopTimer()
			r = NewRoom("bench", domain.DefaultArena(), seats, uint64(i), DefaultConfig())
			for k := range seq {
				seq[k] = 0
			}
			b.StartTimer()
		}
	}
}
