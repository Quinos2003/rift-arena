package integration

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/filereplay"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/memstore"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/game"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/lobby"
)

type player struct {
	conn    *memnet.Conn
	acct    wire.Account
	welcome wire.Welcome
	seq     uint32
}

type matchEnv struct {
	t     *testing.T
	ln    *memnet.Listener
	clk   *stepClock
	accts *memstore.Accounts
	cfg   lobby.Config
}

func newMatchEnv(t *testing.T, grace int) *matchEnv {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e := &matchEnv{t: t, ln: memnet.NewListener(4096), clk: &stepClock{now: time.Unix(4_000_000, 0)}, accts: memstore.NewAccounts()}
	replays, err := filereplay.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.cfg = lobby.DefaultConfig()
	e.cfg.ArenaID = "open"
	e.cfg.Matchmaking.MinTeam, e.cfg.Matchmaking.MaxTeam, e.cfg.Matchmaking.FillWait = 1, 1, 0
	e.cfg.Game.ReconnectGrace = grace
	lb := lobby.New(e.cfg, lobby.Deps{Transport: e.ln, Accounts: e.accts, Entropy: rand.Reader, Replays: replays, Clock: e.clk,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	done := make(chan struct{})
	go func() { _ = lb.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	e.clk.waitTickers(t, 1)
	return e
}

func (e *matchEnv) hello(acct wire.Account) *memnet.Conn {
	c := e.ln.Dial()
	_ = c.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "p", AccountID: acct.AccountID, Secret: acct.Secret}))
	return c
}

// waitFor advances the queue clock until c receives a message of type typ.
func (e *matchEnv) waitFor(c *memnet.Conn, typ uint8) []byte {
	e.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		for len(c.Recv()) > 0 {
			if b := <-c.Recv(); wire.Type(b) == typ {
				return b
			}
		}
		time.Sleep(time.Millisecond)
		e.clk.Advance(e.cfg.QueueTick)
	}
	e.t.Fatalf("no message 0x%02x", typ)
	return nil
}

// startMatch registers two players and waits until both are welcomed.
func (e *matchEnv) startMatch() (*player, *player) {
	ps := []*player{{}, {}}
	for _, p := range ps {
		p.conn = e.hello(wire.Account{})
		a, err := wire.DecodeAccount(e.waitFor(p.conn, wire.MsgAccount))
		if err != nil {
			e.t.Fatal(err)
		}
		p.acct = a
		p.acct.Secret = a.Secret
	}
	for _, p := range ps {
		w, err := wire.DecodeWelcome(e.waitFor(p.conn, wire.MsgWelcome))
		if err != nil {
			e.t.Fatal(err)
		}
		p.welcome = w
	}
	e.clk.waitTickers(e.t, 2)
	if ps[0].welcome.Team != domain.TeamA {
		ps[0], ps[1] = ps[1], ps[0]
	}
	return ps[0], ps[1] // shooter on team A (x=100), target on team B (x=700)
}

// fire sends 4 inputs of trigger-held aim-right and advances 4 ticks.
func (e *matchEnv) fire(p *player) {
	var ins []domain.Input
	for k := 0; k < 4; k++ {
		p.seq++
		ins = append(ins, domain.Input{Seq: p.welcome.NextSeq - 1 + p.seq, Buttons: domain.BtnFire})
	}
	_ = p.conn.Send(wire.EncodeInput(wire.InputMsg{Inputs: ins}))
	if e.clk.live() < 2 {
		// The room has stopped; keep the clock still so lockout deadlines
		// computed in finish() stay in the future while we wait for it.
		time.Sleep(time.Millisecond)
		return
	}
	e.clk.Advance(4 * game.TickDuration)
}

func (s *stepClock) live() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.tickers {
		select {
		case <-t.stop:
		default:
			n++
		}
	}
	return n
}

func drain(c *memnet.Conn) (end *wire.MatchEnd, welcome *wire.Welcome) {
	for len(c.Recv()) > 0 {
		b := <-c.Recv()
		switch wire.Type(b) {
		case wire.MsgMatchEnd:
			m, _ := wire.DecodeMatchEnd(b)
			end = &m
		case wire.MsgWelcome:
			w, _ := wire.DecodeWelcome(b)
			welcome = &w
		}
	}
	return end, welcome
}

func (e *matchEnv) playUntilEnd(shooter *player, extra func(i int)) *wire.MatchEnd {
	e.t.Helper()
	for i, deadline := 0, time.Now().Add(20*time.Second); time.Now().Before(deadline); i++ {
		e.fire(shooter)
		if extra != nil {
			extra(i)
		}
		if end, _ := drain(shooter.conn); end != nil {
			return end
		}
	}
	e.t.Fatal("match did not end")
	return nil
}

func (e *matchEnv) account(id string) domain.Account {
	a, ok, _ := e.accts.Get(context.Background(), id)
	if !ok {
		e.t.Fatalf("account %s missing", id)
	}
	return a
}

func TestReconnectResumesTheMatchWithoutPenalty(t *testing.T) {
	e := newMatchEnv(t, 600)
	shooter, target := e.startMatch()
	_ = target.conn.Close() // the target's socket dies mid-match
	var rejoined *wire.Welcome
	end := e.playUntilEnd(shooter, func(i int) {
		if i == 50 {
			target.conn = e.hello(target.acct)
		}
		if i > 50 && rejoined == nil {
			_, rejoined = drain(target.conn)
		} else if i > 50 {
			drain(target.conn)
		}
	})
	if rejoined == nil || rejoined.PlayerID != target.welcome.PlayerID || rejoined.Tick == 0 {
		t.Fatalf("target was not welcomed back into its seat: %+v", rejoined)
	}
	if end.Winner != int8(domain.TeamA) {
		t.Fatalf("match end %+v", end)
	}
	a := e.account(target.acct.AccountID)
	if a.Dodges != 0 || !a.LockedUntil.IsZero() || a.Games != 1 {
		t.Fatalf("a player who came back must be rated normally, not penalised: %+v", a)
	}
}

func TestLeaverIsRatedAsLossAndLockedOut(t *testing.T) {
	e := newMatchEnv(t, 600)
	shooter, target := e.startMatch()
	_ = target.conn.Close()
	e.playUntilEnd(shooter, nil)
	a := e.account(target.acct.AccountID)
	if a.Dodges != 1 || !a.LockedUntil.After(e.clk.Now()) || a.Games != 1 || a.Rating.R >= domain.DefaultRating {
		t.Fatalf("leaver account %+v", a)
	}
	c := e.hello(target.acct)
	rej, err := wire.DecodeReject(e.waitFor(c, wire.MsgReject))
	if err != nil || rej.Code != wire.RejectLocked || rej.RetryAfter == 0 || rej.RetryAfter > 60 {
		t.Fatalf("locked player should be refused with a retry-after <= 60s: %+v %v", rej, err)
	}
	if s := e.account(shooter.acct.AccountID); s.Dodges != 0 || s.Wins != 1 {
		t.Fatalf("stayer %+v", s)
	}
}

func TestAbandonedMatchIsUnratedButLeaversArePenalised(t *testing.T) {
	e := newMatchEnv(t, 30)
	shooter, target := e.startMatch()
	_ = shooter.conn.Close()
	_ = target.conn.Close()
	for i := 0; i < 400; i++ {
		e.clk.Advance(4 * game.TickDuration)
		if a := e.account(shooter.acct.AccountID); a.Dodges > 0 && e.account(target.acct.AccountID).Dodges > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for _, p := range []*player{shooter, target} {
		a := e.account(p.acct.AccountID)
		if a.Dodges != 1 || a.Games != 0 || a.Rating != domain.NewRating() {
			t.Fatalf("abandoned match must not be rated, only penalised: %+v", a)
		}
	}
}

// The leaver's team wins on the clock, yet the leaver is rated as a loss.
func TestLeaverOnWinningTeamStillLoses(t *testing.T) {
	e := newMatchEnv(t, 600)
	shooter, target := e.startMatch()
	for i := 0; i < 100; i++ { // score a few kills first
		e.fire(shooter)
		drain(shooter.conn)
		drain(target.conn)
	}
	_ = shooter.conn.Close()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && e.clk.live() >= 2; {
		e.clk.Advance(4 * game.TickDuration)
		drain(target.conn)
	}
	settled := func() bool {
		return e.account(shooter.acct.AccountID).Dodges > 0 && e.account(target.acct.AccountID).Games > 0
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !settled(); {
		time.Sleep(time.Millisecond)
	}
	s := e.account(shooter.acct.AccountID)
	if s.Dodges != 1 || s.Wins != 0 || s.Games != 1 || s.Rating.R >= domain.DefaultRating {
		t.Fatalf("leaver on the winning team must be rated as a loss: %+v", s)
	}
	if tg := e.account(target.acct.AccountID); tg.Wins != 0 || tg.Dodges != 0 || tg.Games != 1 {
		t.Fatalf("stayer on the losing team: %+v", tg)
	}
}
