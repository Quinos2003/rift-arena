// Command riftload is an in-process load test: it runs many full rooms of
// bots over in-memory pipes at real time and reports tick time and
// bandwidth from the same metrics recorder riftd serves at /debug/metrics.
package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/sysclock"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/game"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/metrics"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/predict"
)

func main() {
	rooms := flag.Int("rooms", 10, "concurrent rooms")
	players := flag.Int("players", 16, "players per room (even)")
	seconds := flag.Int("seconds", 15, "test duration")
	arenaID := flag.String("arena", "foundry", "arena id")
	flag.Parse()
	if *players%2 != 0 || *players < 2 || domain.ArenaByID(*arenaID) == nil {
		fmt.Fprintln(os.Stderr, "riftload: players must be even and >= 2, and the arena must exist")
		os.Exit(2)
	}
	rec := &metrics.Recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*seconds)*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	var botStats sync.Map
	start := time.Now()
	for i := 0; i < *rooms; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			mispredict := runRoom(ctx, i, *players, *arenaID, rec)
			botStats.Store(i, mispredict)
		}(i)
	}
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				report("progress", rec.Snapshot(), time.Since(start), *rooms**players)
			}
		}
	}()
	wg.Wait()
	mis := 0
	botStats.Range(func(_, v any) bool { mis += v.(int); return true })
	report("final", rec.Snapshot(), time.Since(start), *rooms**players)
	fmt.Printf("  bots' mispredictions: %d   GOMAXPROCS: %d\n", mis, runtime.GOMAXPROCS(0))
}

func report(label string, s metrics.Snapshot, elapsed time.Duration, players int) {
	secs := elapsed.Seconds()
	budget := float64(time.Second/domain.TickRate) / float64(time.Microsecond)
	fmt.Printf("%s after %.0fs: rooms %d, ticks %d (%.0f/s)\n", label, secs, s.RoomsRunning, s.Ticks, float64(s.Ticks)/secs)
	fmt.Printf("  tick time: mean %.0f us, p50 <= %d us, p99 <= %s, max %d us (budget %.0f us)\n",
		s.TickMeanMicros, s.TickP50Micros, p99(s.TickP99Micros), s.TickMaxMicros, budget)
	fmt.Printf("  snapshots: %.1f KB/s total, %.2f KB/s per player, %.0f B average\n",
		float64(s.BytesSent)/secs/1024, float64(s.BytesSent)/secs/1024/float64(players),
		float64(s.BytesSent)/math.Max(1, float64(s.MessagesSent)))
}

func p99(v int64) string {
	if v < 0 {
		return "beyond 16 ms"
	}
	return fmt.Sprintf("%d us", v)
}

type bot struct {
	conn *memnet.Conn
	pc   *predict.Client
	rng  *domain.RNG
	held uint8
}

// runRoom plays one room until ctx ends and returns total mispredictions.
func runRoom(ctx context.Context, idx, players int, arenaID string, rec *metrics.Recorder) int {
	var seats []game.Seat
	bots := make([]*bot, players)
	for p := 0; p < players; p++ {
		s, c := memnet.Pipe(fmt.Sprintf("r%d-p%d", idx, p), 512)
		seats = append(seats, game.Seat{ID: uint16(p + 1), Team: uint8(p % 2), Name: fmt.Sprintf("bot%d", p), Token: fmt.Sprint(p), Conn: s})
		bots[p] = &bot{conn: c, rng: domain.NewRNG(uint64(idx*1000 + p))}
	}
	room := game.NewRoom(fmt.Sprintf("load-%d", idx), domain.ArenaByID(arenaID), seats, uint64(idx), game.DefaultConfig())
	room.SetProbe(rec)
	rec.RoomStarted()
	defer rec.RoomEnded()
	roomCtx, stop := context.WithCancel(ctx)
	defer stop()
	go room.Run(roomCtx, sysclock.Clock{})

	t := time.NewTicker(time.Second / domain.TickRate)
	defer t.Stop()
	for tick := 0; ; tick++ {
		select {
		case <-ctx.Done():
			mis := 0
			for _, b := range bots {
				if b.pc != nil {
					mis += b.pc.Mispredictions
				}
			}
			return mis
		case <-t.C:
			for _, b := range bots {
				b.step(tick)
			}
		}
	}
}

func (b *bot) step(tick int) {
	for len(b.conn.Recv()) > 0 {
		m := <-b.conn.Recv()
		switch wire.Type(m) {
		case wire.MsgWelcome:
			if b.pc == nil {
				if w, err := wire.DecodeWelcome(m); err == nil {
					b.pc = predict.New(w)
				}
			}
		case wire.MsgSnapshot:
			if b.pc != nil {
				_ = b.pc.HandleSnapshot(m)
			}
		}
	}
	if b.pc == nil || b.pc.Latest == nil {
		return
	}
	if tick%40 == 0 {
		b.held = uint8(b.rng.Intn(16))
	}
	buttons, aim := b.held, uint16(0)
	// Fire at the nearest living enemy as drawn.
	best := math.MaxFloat64
	for _, e := range b.pc.Latest.Entities {
		if e.Team == b.pc.Team {
			continue
		}
		pos, alive, ok := b.pc.InterpolatedState(e.ID, b.pc.RenderTime())
		if !ok || !alive {
			continue
		}
		dx, dy := float64(pos.X-b.pc.Pos.X), float64(pos.Y-b.pc.Pos.Y)
		if d := dx*dx + dy*dy; d < best {
			best, aim = d, domain.AimFromAngle(math.Atan2(dy, dx))
		}
	}
	if best < math.MaxFloat64 {
		buttons |= domain.BtnFire
	}
	b.pc.Advance(1.0 / domain.TickRate)
	b.pc.Step(buttons, aim)
	_ = b.conn.Send(b.pc.InputPacket())
}
