// Package integration runs the real room, wire codec and reference client
// over in-memory pipes behind the network conditioner, on a virtual clock.
package integration

import (
	"math"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/netcond"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/game"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/predict"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/replay"
)

type bot func(tick int, c *predict.Client) (buttons uint8, aim uint16)

type harness struct {
	t       *testing.T
	room    *game.Room
	links   []*netcond.Conn
	conns   []*memnet.Conn
	clients []*predict.Client
	now     time.Time
	tick    int
}

func newHarness(t *testing.T, arena *domain.Arena, cfg netcond.Config) *harness {
	h := &harness{t: t, now: time.Unix(1_000_000, 0)}
	var seats []game.Seat
	for i := 0; i < 2; i++ {
		s, c := memnet.Pipe("p", 1024)
		cfg.Seed += uint64(i) + 1
		link := netcond.Wrap(s, cfg, h.now)
		h.links = append(h.links, link)
		h.conns = append(h.conns, c)
		seats = append(seats, game.Seat{ID: uint16(i + 1), Team: uint8(i), Name: "bot", Conn: link})
	}
	h.clients = make([]*predict.Client, 2)
	h.room = game.NewRoom("it", arena, seats, 77, game.DefaultConfig())
	return h
}

func (h *harness) pump() {
	for _, l := range h.links {
		l.Pump(h.now)
	}
}

// step advances one 60 Hz tick of virtual time on every party.
func (h *harness) step(bots []bot) {
	h.tick++
	h.now = h.now.Add(game.TickDuration)
	for i, conn := range h.conns {
		for len(conn.Recv()) > 0 {
			b := <-conn.Recv()
			switch wire.Type(b) {
			case wire.MsgWelcome:
				w, err := wire.DecodeWelcome(b)
				if err != nil {
					h.t.Fatal(err)
				}
				if h.clients[i] == nil { // repeated Welcomes are expected until we speak
					h.clients[i] = predict.New(w)
				}
			case wire.MsgSnapshot:
				if c := h.clients[i]; c != nil {
					_ = c.HandleSnapshot(b) // missing bases are expected under loss
				}
			}
		}
		c := h.clients[i]
		if c == nil || c.Latest == nil {
			continue
		}
		c.Advance(1.0 / domain.TickRate)
		btn, aim := bots[i](h.tick, c)
		c.Step(btn, aim)
		_ = conn.Send(c.InputPacket())
	}
	h.pump()
	h.room.Tick()
	h.pump()
}

func wander(seed uint64) bot {
	rng := domain.NewRNG(seed)
	var held uint8
	return func(tick int, _ *predict.Client) (uint8, uint16) {
		if tick%30 == 0 {
			held = uint8(rng.Intn(16))
		}
		return held, 0
	}
}

func idle(int, *predict.Client) (uint8, uint16) { return 0, 0 }

var lossy = netcond.Config{
	Up:   netcond.Profile{Latency: 50 * time.Millisecond, Jitter: 15 * time.Millisecond, Loss: 0.05},
	Down: netcond.Profile{Latency: 50 * time.Millisecond, Jitter: 15 * time.Millisecond, Loss: 0.05},
}

func TestPredictionStaysExactUnderLatencyAndLoss(t *testing.T) {
	h := newHarness(t, domain.DefaultArena(), lossy)
	bots := []bot{wander(1), wander(2)}
	for i := 0; i < 1800; i++ { // 30 s
		h.step(bots)
	}
	for i := 0; i < 60; i++ { // let everything settle
		h.step([]bot{idle, idle})
	}
	for i, c := range h.clients {
		srv := h.room.World().Player(c.Self)
		if c.Mispredictions != 0 {
			t.Errorf("client %d: %d mispredictions; prediction must be exact for movement", i, c.Mispredictions)
		}
		if c.Pos != srv.Pos {
			t.Errorf("client %d did not converge: client %+v server %+v", i, c.Pos, srv.Pos)
		}
		if c.Reconciles < 500 {
			t.Errorf("client %d reconciled only %d times", i, c.Reconciles)
		}
		st := h.room.Stats(c.Self)
		ratio := float64(st.DeltaSnapshots) / float64(st.SnapshotsSent)
		t.Logf("client %d: snapshots %d (delta %.0f%%), avg %d B, dup inputs %d, missing base %d, pending %d",
			i, st.SnapshotsSent, ratio*100, st.BytesSent/st.SnapshotsSent, st.DupInputs, c.MissingBase, c.Pending())
		if ratio < 0.8 {
			t.Errorf("client %d: only %.0f%% delta snapshots", i, ratio*100)
		}
		if st.DupInputs == 0 {
			t.Errorf("client %d: expected redundant inputs to be deduplicated", i)
		}
	}
	res := h.room.Result()
	if err := replay.Verify(res.Replay); err != nil {
		t.Fatalf("networked match does not replay: %v", err)
	}
}

// The shooter aims at the interpolated (past) position of a strafing target.
// Lag compensation must turn what the shooter saw into hits.
func TestLagCompensatedHitsUnderLatency(t *testing.T) {
	cases := []struct {
		name    string
		cfg     netcond.Config
		minRate float64
	}{
		{"lan", netcond.Config{}, 0.95},
		{"100ms-rtt-lossy", lossy, 0.9},
		{"200ms-rtt", netcond.Config{
			Up:   netcond.Profile{Latency: 100 * time.Millisecond, Jitter: 10 * time.Millisecond},
			Down: netcond.Profile{Latency: 100 * time.Millisecond, Jitter: 10 * time.Millisecond},
		}, 0.9},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, domain.OpenArena(), tc.cfg)
			shooter := func(tick int, c *predict.Client) (uint8, uint16) {
				target, alive, ok := c.InterpolatedState(2, c.RenderTime())
				if !ok || !alive {
					return 0, 0
				}
				aim := domain.AimFromAngle(math.Atan2(float64(target.Y-c.Pos.Y), float64(target.X-c.Pos.X)))
				return domain.BtnFire, aim
			}
			strafer := func(tick int, _ *predict.Client) (uint8, uint16) {
				if (tick/40)%2 == 0 {
					return domain.BtnUp, 0
				}
				return domain.BtnDown, 0
			}
			shots, hits, naive, postKill := 0, 0, 0, 0
			for i := 0; i < 3600; i++ {
				targetAlive := h.room.World().Player(2).Alive
				h.step([]bot{shooter, strafer})
				w := h.room.World()
				for _, e := range w.Events {
					if e.Kind != domain.EvShot || e.A != 1 {
						continue
					}
					if !targetAlive {
						// Fired before the shooter could see the kill land; a dead
						// player cannot be hit, so these are not lag-comp misses.
						postKill++
						continue
					}
					shots++
					if e.B == 2 {
						hits++
					}
					// Counterfactual: the same shot against present-time positions.
					aimX, aimY := float64(e.To.X-e.From.X), float64(e.To.Y-e.From.Y)
					aim := domain.AimFromAngle(math.Atan2(aimY, aimX))
					tgt := w.Player(2)
					res := domain.TraceShot(w.Arena, e.From, aim, []domain.Vec{tgt.Pos}, []bool{false})
					if res.Victim == 0 {
						naive++
					}
				}
			}
			rate := float64(hits) / float64(shots)
			t.Logf("%s: rewind %d/%d hits (%.1f%%), without rewind %d (%.1f%%), shots at a corpse %d",
				tc.name, hits, shots, rate*100, naive, 100*float64(naive)/float64(shots), postKill)
			if shots < 60 || rate < tc.minRate {
				t.Fatalf("hit rate %.2f below %.2f over %d shots", rate, tc.minRate, shots)
			}
			if tc.cfg.Down.Latency >= 100*time.Millisecond && naive*2 > hits {
				t.Fatalf("at high latency the unrewound world should miss most shots: naive %d vs %d", naive, hits)
			}
		})
	}
}
