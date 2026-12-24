// Command riftd is the Rift Arena game server and the composition root that
// wires adapters into the core.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/multi"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/netcond"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/replayhttp"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/udp"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/ws"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/filereplay"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/memstore"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/pgstore"
	"github.com/Quinos2003/rift-arena/server/internal/adapters/outbound/sysclock"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/lobby"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/metrics"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/replay"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/replayview"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "verify" {
		os.Exit(verify(os.Args[2:]))
	}
	if err := serve(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "riftd:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("riftd", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "HTTP listen address (use :8080 to listen on all interfaces)")
	static := fs.String("static", "", "directory of built client files to serve at /")
	arena := fs.String("arena", "rotation", "arena id (foundry, canyon, twin-gates, open) or rotation")
	minTeam := fs.Int("min-team", 3, "smallest team size a match may start with (1 for local testing)")
	maxTeam := fs.Int("max-team", 8, "largest team size")
	fillWait := fs.Duration("fill-wait", 10*time.Second, "how long a reachable match waits for more players")
	replays := fs.String("replays", "data/replays", "directory for replay files")
	origins := fs.String("allow-origin", "localhost:5173", "comma-separated extra WebSocket origins (dev server)")
	udpAddr := fs.String("udp-addr", "", "also serve the UDP transport on this address (for example 127.0.0.1:7777; on Fly.io fly-global-services:7777)")
	maxConns := fs.Int64("max-conns", 1000, "maximum concurrent WebSocket connections")
	debugAddr := fs.String("debug-addr", "", "serve /debug/metrics on this separate address instead of the main one (keeps it off the public listener)")
	lat := fs.Duration("net-latency", 0, "simulated one-way latency per direction")
	jit := fs.Duration("net-jitter", 0, "simulated jitter per direction")
	loss := fs.Float64("net-loss", 0, "simulated packet loss per direction (0..1)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := filereplay.New(*replays)
	if err != nil {
		return err
	}
	// The DSN comes from the environment so credentials stay out of argv.
	var accounts ports.AccountStore = memstore.NewAccounts()
	if dsn := os.Getenv("RIFT_PG_DSN"); dsn != "" {
		pg, err := pgstore.Open(ctx, dsn)
		if err != nil {
			return err
		}
		defer pg.Close()
		accounts = pg
		log.Info("accounts in postgres")
	} else {
		log.Warn("RIFT_PG_DSN not set: accounts are in memory and lost on restart")
	}
	wsrv := ws.NewServer(ctx, log, splitList(*origins))
	wsrv.MaxConns = *maxConns
	var transport ports.Transport = wsrv
	if *udpAddr != "" {
		us, err := udp.Listen(ctx, *udpAddr, log, udp.Options{MaxSessions: int(*maxConns)})
		if err != nil {
			return err
		}
		log.Info("udp transport", "addr", us.Addr().String())
		transport = multi.Merge(ctx, wsrv, us)
	}
	if *lat > 0 || *jit > 0 || *loss > 0 {
		p := netcond.Profile{Latency: *lat, Jitter: *jit, Loss: *loss}
		transport = &netcond.Transport{Inner: transport, Cfg: netcond.Config{Up: p, Down: p, Seed: uint64(time.Now().UnixNano())}}
		log.Warn("network conditioner enabled", "latency", *lat, "jitter", *jit, "loss", *loss)
	}

	rec := &metrics.Recorder{}
	cfg := lobby.DefaultConfig()
	cfg.ArenaID = *arena
	cfg.Matchmaking.MinTeam = *minTeam
	cfg.Matchmaking.MaxTeam = *maxTeam
	cfg.Matchmaking.FillWait = *fillWait
	lb := lobby.New(cfg, lobby.Deps{
		Transport: transport,
		Accounts:  accounts,
		Entropy:   rand.Reader,
		Replays:   store,
		Clock:     sysclock.Clock{},
		Log:       log,
		Metrics:   rec,
	})

	mux := http.NewServeMux()
	mux.Handle("/ws", wsrv)
	replayhttp.Register(mux, replayview.New(replayview.DefaultConfig(), store), log)
	metricsHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rec.Snapshot())
	}
	var debug *http.Server
	if *debugAddr == "" {
		mux.HandleFunc("/debug/metrics", metricsHandler)
	} else {
		dm := http.NewServeMux()
		dm.HandleFunc("/debug/metrics", metricsHandler)
		debug = &http.Server{Addr: *debugAddr, Handler: dm, ReadHeaderTimeout: 5 * time.Second}
	}
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	if *static != "" {
		mux.Handle("/", http.FileServer(http.Dir(*static)))
	}
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 3)
	go func() { errc <- lb.Run(ctx) }()
	go func() {
		log.Info("listening", "addr", *addr, "static", *static, "arena", *arena, "team", fmt.Sprintf("%d-%d", *minTeam, *maxTeam))
		if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	if debug != nil {
		go func() {
			log.Info("debug listener", "addr", *debugAddr)
			if err := debug.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	select {
	case <-ctx.Done():
	case err := <-errc:
		stop()
		return err
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(shutdown)
	if debug != nil {
		_ = debug.Shutdown(shutdown)
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// verify replays one or more replay files and checks every hash checkpoint.
func verify(paths []string) int {
	if len(paths) == 0 {
		fmt.Fprintln(os.Stderr, "usage: riftd verify <file.replay.json>...")
		return 2
	}
	code := 0
	for _, p := range paths {
		r, err := filereplay.LoadFile(p)
		if err == nil {
			err = replay.Verify(r)
		}
		if err != nil {
			fmt.Printf("FAIL %s: %v\n", p, err)
			code = 1
			continue
		}
		fmt.Printf("ok   %s (%d ticks, %d checkpoints)\n", p, r.FinalTick, len(r.Checkpoints))
	}
	return code
}
