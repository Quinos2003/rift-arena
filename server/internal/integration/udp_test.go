package integration

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/netcond"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/udp"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/filereplay"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/memstore"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/sysclock"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/lobby"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/predict"
)

type udpBot struct {
	acct       wire.Account
	pc         *predict.Client
	snaps      int
	mispredict int
}

// runUDPBot registers (re-sending Hello until the Account reply gets
// through), waits for Welcome, then plays at 60 Hz for d.
func runUDPBot(t *testing.T, addr string, buttons uint8, d time.Duration) udpBot {
	c, err := udp.Dial(addr)
	if err != nil {
		t.Error(err)
		return udpBot{}
	}
	defer c.Close()
	var bot udpBot
	hello := wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "udp"})
	resend := time.NewTicker(100 * time.Millisecond)
	defer resend.Stop()
	_ = c.Send(hello)
	deadline := time.After(10 * time.Second)
	for bot.pc == nil {
		select {
		case b, ok := <-c.Recv():
			if !ok {
				t.Error("udp conn closed during login")
				return bot
			}
			switch wire.Type(b) {
			case wire.MsgAccount:
				bot.acct, _ = wire.DecodeAccount(b)
			case wire.MsgWelcome:
				w, err := wire.DecodeWelcome(b)
				if err == nil {
					bot.pc = predict.New(w)
				}
			}
		case <-resend.C:
			if bot.acct.AccountID == "" {
				_ = c.Send(hello)
			}
		case <-deadline:
			t.Error("never welcomed over lossy UDP")
			return bot
		}
	}
	tick := time.NewTicker(time.Second / domain.TickRate)
	defer tick.Stop()
	end := time.After(d)
	for {
		select {
		case b, ok := <-c.Recv():
			if !ok {
				return bot
			}
			if wire.Type(b) == wire.MsgSnapshot && bot.pc.HandleSnapshot(b) == nil {
				bot.snaps++
			}
		case <-tick.C:
			if bot.pc.Latest == nil {
				continue
			}
			bot.pc.Advance(1.0 / domain.TickRate)
			bot.pc.Step(buttons, 0)
			_ = c.Send(bot.pc.InputPacket())
		case <-end:
			bot.mispredict = bot.pc.Mispredictions
			return bot
		}
	}
}

// Two bots log in and play over real UDP sockets with 10% loss each way:
// registration, Welcome and snapshots must all survive the loss.
func TestPlayableOverLossyUDP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	us, err := udp.Listen(ctx, "127.0.0.1:0", log, udp.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := netcond.Profile{Loss: 0.10, Latency: 20 * time.Millisecond, Jitter: 5 * time.Millisecond}
	transport := &netcond.Transport{Inner: us, Cfg: netcond.Config{Up: p, Down: p, Seed: 9}}
	replays, _ := filereplay.New(t.TempDir())
	cfg := lobby.DefaultConfig()
	cfg.ArenaID = "open"
	cfg.Matchmaking.MinTeam, cfg.Matchmaking.MaxTeam, cfg.Matchmaking.FillWait = 1, 1, 0
	lb := lobby.New(cfg, lobby.Deps{Transport: transport, Accounts: memstore.NewAccounts(), Entropy: rand.Reader,
		Replays: replays, Clock: sysclock.Clock{}, Log: log})
	go func() { _ = lb.Run(ctx) }()

	var wg sync.WaitGroup
	bots := make([]udpBot, 2)
	for i := range bots {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			bots[i] = runUDPBot(t, us.Addr().String(), []uint8{domain.BtnDown, domain.BtnUp}[i], 2*time.Second)
		}(i)
	}
	wg.Wait()
	for i, b := range bots {
		if b.acct.Secret == "" {
			t.Errorf("bot %d did not receive its secret", i)
		}
		if b.snaps < 30 {
			t.Errorf("bot %d decoded only %d snapshots in 2s", i, b.snaps)
		}
		if b.mispredict != 0 {
			t.Errorf("bot %d mispredicted %d times", i, b.mispredict)
		}
		t.Logf("bot %d: %d snapshots, missing bases %d", i, b.snaps, b.pc.MissingBase)
	}
}
