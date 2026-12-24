package integration

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/filereplay"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/memstore"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/game"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/lobby"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/replay"
)

// stepClock is a ports.Clock whose tickers fire only when Advance is called,
// letting a test run a ten-minute match in well under a second.
type stepClock struct {
	mu      sync.Mutex
	now     time.Time
	tickers []*stepTicker
}

type stepTicker struct {
	c    chan time.Time
	stop chan struct{}
	once sync.Once
}

func (t *stepTicker) C() <-chan time.Time { return t.c }
func (t *stepTicker) Stop()               { t.once.Do(func() { close(t.stop) }) }

func (s *stepClock) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *stepClock) NewTicker(time.Duration) ports.Ticker {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &stepTicker{c: make(chan time.Time), stop: make(chan struct{})}
	s.tickers = append(s.tickers, t)
	return t
}

// Advance moves time forward and delivers one tick to every live ticker,
// blocking until each has taken it.
func (s *stepClock) Advance(d time.Duration) {
	s.mu.Lock()
	s.now = s.now.Add(d)
	now := s.now
	ts := append([]*stepTicker(nil), s.tickers...)
	s.mu.Unlock()
	for _, t := range ts {
		select {
		case t.c <- now:
		case <-t.stop:
		}
	}
}

func (s *stepClock) waitTickers(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		got := len(s.tickers)
		s.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d tickers", n)
}

func TestLobbyRunsRankedMatchEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clk := &stepClock{now: time.Unix(2_000_000, 0)}
	ln := memnet.NewListener(4096)
	accts := memstore.NewAccounts()
	replays, err := filereplay.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := lobby.DefaultConfig()
	cfg.ArenaID = "open"
	cfg.Matchmaking.MinTeam, cfg.Matchmaking.MaxTeam, cfg.Matchmaking.FillWait = 1, 1, 0
	lb := lobby.New(cfg, lobby.Deps{
		Transport: ln, Accounts: accts, Entropy: rand.Reader, Replays: replays, Clock: clk,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	done := make(chan error, 1)
	go func() { done <- lb.Run(ctx) }()

	shooter, target := ln.Dial(), ln.Dial()
	_ = shooter.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "shooter"}))
	_ = target.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "target"}))
	var targetID string

	clk.waitTickers(t, 1) // lobby queue ticker
	var me wire.Welcome
	welcomed := false
	for deadline := time.Now().Add(5 * time.Second); !welcomed && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond) // let handshake goroutines run
		clk.Advance(cfg.QueueTick)
		for len(target.Recv()) > 0 {
			if b := <-target.Recv(); wire.Type(b) == wire.MsgAccount {
				a, err := wire.DecodeAccount(b)
				if err != nil || a.Secret == "" {
					t.Fatalf("registration must return a secret: %+v %v", a, err)
				}
				targetID = a.AccountID
			}
		}
		for len(shooter.Recv()) > 0 {
			b := <-shooter.Recv()
			if wire.Type(b) == wire.MsgWelcome {
				me, _ = wire.DecodeWelcome(b)
				welcomed = true
			}
		}
	}
	if !welcomed {
		t.Fatal("never matched")
	}
	if me.Arena.ID != "open" || len(me.Roster) != 2 {
		t.Fatalf("welcome %+v", me)
	}

	clk.waitTickers(t, 2) // match room ticker
	// On the open arena team A spawns at x=100 and team B at x=700 on the
	// same line, so aiming at the other spawn with the trigger held wins 50-0.
	aim := uint16(0)
	if me.Team == domain.TeamB {
		aim = 32768
	}
	var seq uint32
	var end *wire.MatchEnd
	// Once the room stops, Advance no longer blocks; the deadline bounds the
	// wait for finish() to rate, save the replay and send MatchEnd.
	for deadline := time.Now().Add(20 * time.Second); end == nil && time.Now().Before(deadline); {
		var ins []domain.Input
		for k := 0; k < 4; k++ {
			seq++
			ins = append(ins, domain.Input{Seq: seq, Buttons: domain.BtnFire, Aim: aim})
		}
		_ = shooter.Send(wire.EncodeInput(wire.InputMsg{Inputs: ins}))
		clk.Advance(4 * game.TickDuration)
		if seq > 4*domain.MatchTicks {
			time.Sleep(time.Millisecond)
		}
		for _, c := range []*memnet.Conn{shooter, target} {
			for len(c.Recv()) > 0 {
				b := <-c.Recv()
				if wire.Type(b) == wire.MsgMatchEnd && c == shooter {
					m, err := wire.DecodeMatchEnd(b)
					if err != nil {
						t.Fatal(err)
					}
					end = &m
				}
			}
		}
	}
	if end == nil {
		t.Fatal("match never ended")
	}
	if end.Winner != int8(me.Team) || end.Score[me.Team] != domain.KillTarget || end.RatingAfter <= end.RatingBefore {
		t.Fatalf("match end %+v", end)
	}
	acct, ok, _ := accts.Get(ctx, targetID)
	if !ok || acct.Rating.R >= domain.DefaultRating || acct.Games != 1 || acct.Wins != 0 {
		t.Fatalf("loser account not updated: %+v", acct)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The stored replay must reproduce the match exactly.
	entries, err := replays.List(context.Background(), 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("replays %v err %v", entries, err)
	}
	rep, err := replays.Load(context.Background(), entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := replay.Verify(rep); err != nil {
		t.Fatal(err)
	}
	w, _ := replay.Run(rep, nil)
	if w.Score[me.Team] != domain.KillTarget {
		t.Fatalf("replayed score %v", w.Score)
	}
}
