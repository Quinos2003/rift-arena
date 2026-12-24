package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/filereplay"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/memstore"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/lobby"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type authEnv struct {
	ln   *memnet.Listener
	clk  *stepClock
	logs *syncBuf
}

func startLobby(t *testing.T) *authEnv {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	env := &authEnv{ln: memnet.NewListener(256), clk: &stepClock{now: time.Unix(3_000_000, 0)}, logs: &syncBuf{}}
	replays, err := filereplay.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := lobby.DefaultConfig()
	cfg.Matchmaking.MinTeam = 4 // never start a match in these tests
	lb := lobby.New(cfg, lobby.Deps{
		Transport: env.ln, Accounts: memstore.NewAccounts(), Entropy: rand.Reader,
		Replays: replays, Clock: env.clk, Log: slog.New(slog.NewTextHandler(env.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	done := make(chan struct{})
	go func() { _ = lb.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	env.clk.waitTickers(t, 1)
	return env
}

// await returns the first message of type typ on c, failing after 2 s.
func await(t *testing.T, c *memnet.Conn, typ uint8) []byte {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case b, ok := <-c.Recv():
			if !ok {
				t.Fatalf("conn closed while waiting for 0x%02x", typ)
			}
			if wire.Type(b) == typ {
				return b
			}
		case <-deadline:
			t.Fatalf("no 0x%02x within 2s", typ)
		}
	}
}

func register(t *testing.T, env *authEnv, ip string) (*memnet.Conn, wire.Account) {
	t.Helper()
	c := env.ln.DialFrom(ip)
	_ = c.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "p"}))
	a, err := wire.DecodeAccount(await(t, c, wire.MsgAccount))
	if err != nil || a.Secret == "" {
		t.Fatalf("register: %+v %v", a, err)
	}
	return c, a
}

func awaitClosed(t *testing.T, c *memnet.Conn) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-c.Recv():
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("connection not closed")
		}
	}
}

// A second connection that claims the first one's account without the
// secret is rejected with a bare code, and the first session is unaffected.
func TestHijackProbeIsRejected(t *testing.T) {
	env := startLobby(t)
	victim, acct := register(t, env, "10.0.0.1")
	for _, probe := range []string{"", strings.Repeat("0", 64), acct.Secret[:63] + "x"} {
		attacker := env.ln.DialFrom("10.0.0.9")
		_ = attacker.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "evil", AccountID: acct.AccountID, Secret: probe}))
		rej, err := wire.DecodeReject(await(t, attacker, wire.MsgReject))
		if err != nil || rej.Code != wire.RejectAuth {
			t.Fatalf("probe %q: reject %+v %v", probe, rej, err)
		}
		awaitClosed(t, attacker)
	}
	// The victim is still queued: it keeps receiving queue status.
	env.clk.Advance(250 * time.Millisecond)
	await(t, victim, wire.MsgQueue)
	// And can still log in with its real secret.
	again := env.ln.DialFrom("10.0.0.1")
	_ = again.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "p", AccountID: acct.AccountID, Secret: acct.Secret}))
	if a, _ := wire.DecodeAccount(await(t, again, wire.MsgAccount)); a.AccountID != acct.AccountID || a.Secret != "" {
		t.Fatalf("login: %+v", a)
	}
}

func TestSecretsNeverReachTheLog(t *testing.T) {
	env := startLobby(t)
	_, acct := register(t, env, "10.0.0.1")
	wrong := strings.Repeat("ab", 32)
	c := env.ln.DialFrom("10.0.0.1")
	_ = c.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "p", AccountID: acct.AccountID, Secret: wrong}))
	await(t, c, wire.MsgReject)
	logs := env.logs.String()
	if !strings.Contains(logs, "identify failed") {
		t.Fatalf("expected the failure to be logged:\n%s", logs)
	}
	for _, s := range []string{acct.Secret, wrong} {
		if strings.Contains(logs, s) {
			t.Fatalf("log contains a secret:\n%s", logs)
		}
	}
}

func TestRegistrationRateLimitReachesClientAsCode(t *testing.T) {
	env := startLobby(t)
	for i := 0; i < 3; i++ {
		register(t, env, "10.1.1.1")
	}
	c := env.ln.DialFrom("10.1.1.1")
	_ = c.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "p"}))
	rej, err := wire.DecodeReject(await(t, c, wire.MsgReject))
	if err != nil || rej.Code != wire.RejectRateLimited || rej.RetryAfter == 0 {
		t.Fatalf("reject %+v %v", rej, err)
	}
	register(t, env, "10.1.1.2")
}

func TestVersionMismatchIsRejected(t *testing.T) {
	env := startLobby(t)
	c := env.ln.Dial()
	_ = c.Send(wire.EncodeHello(wire.Hello{Version: wire.Version + 1, Name: "p"}))
	rej, _ := wire.DecodeReject(await(t, c, wire.MsgReject))
	if rej.Code != wire.RejectVersion {
		t.Fatalf("reject %+v", rej)
	}
	awaitClosed(t, c)
}

// Over datagrams the Account reply can be lost; a repeated Hello on the same
// connection gets the same reply, secret included, instead of a new account.
func TestRepeatedHelloRepeatsTheAccountReply(t *testing.T) {
	env := startLobby(t)
	c, first := register(t, env, "10.2.2.2")
	_ = c.Send(wire.EncodeHello(wire.Hello{Version: wire.Version, Name: "p"}))
	env.clk.Advance(250 * time.Millisecond)
	again, err := wire.DecodeAccount(await(t, c, wire.MsgAccount))
	if err != nil || again != first {
		t.Fatalf("repeat %+v want %+v (%v)", again, first, err)
	}
}
