// Package lobby accepts connections, runs the handshake, feeds the
// matchmaker and owns the lifecycle of every match: start the room, rate
// the result, store the replay, tell the players.
package lobby

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/accounts"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/game"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/matchmaking"
	"github.com/Quinos2003/rift-arena/server/internal/core/service/metrics"
)

// RotateArenas as Config.ArenaID cycles through domain.RankedArenas.
const RotateArenas = "rotation"

// arenaFor picks the arena for the n-th match (1-based).
func arenaFor(configured string, n int) string {
	if configured != RotateArenas {
		return configured
	}
	ranked := domain.RankedArenas()
	return ranked[(n-1)%len(ranked)]
}

// Config tunes the lobby.
type Config struct {
	Matchmaking  matchmaking.Config
	Game         game.Config
	ArenaID      string
	HelloTimeout time.Duration
	QueueTick    time.Duration
}

// DefaultConfig is the production default.
func DefaultConfig() Config {
	return Config{
		Matchmaking:  matchmaking.DefaultConfig(),
		Game:         game.DefaultConfig(),
		ArenaID:      RotateArenas,
		HelloTimeout: 5 * time.Second,
		QueueTick:    250 * time.Millisecond,
	}
}

// Deps are the ports the lobby drives.
type Deps struct {
	Transport ports.Transport
	Accounts  ports.AccountStore
	Entropy   ports.Entropy
	Replays   ports.ReplayStore
	Clock     ports.Clock
	Log       *slog.Logger
	Metrics   *metrics.Recorder // optional
}

// Lobby is the server's front door.
type Lobby struct {
	cfg      Config
	deps     Deps
	mm       *matchmaking.Matchmaker
	accounts *accounts.Service
	joins    chan *matchmaking.Ticket

	mu      sync.Mutex
	active  map[string]*game.Room // account id -> running match
	rooms   map[string]*game.Room // match id -> running match
	latest  string                // id of the most recently started match
	matches int
	wg      sync.WaitGroup
}

// New creates a lobby.
func New(cfg Config, deps Deps) *Lobby {
	return &Lobby{
		cfg: cfg, deps: deps,
		mm:       matchmaking.New(cfg.Matchmaking, deps.Clock),
		accounts: accounts.New(deps.Accounts, deps.Entropy, deps.Clock),
		joins:    make(chan *matchmaking.Ticket, 64),
		active:   map[string]*game.Room{},
		rooms:    map[string]*game.Room{},
	}
}

// Run serves until ctx ends, then waits for running matches to finish.
func (l *Lobby) Run(ctx context.Context) error {
	if l.cfg.ArenaID != RotateArenas && domain.ArenaByID(l.cfg.ArenaID) == nil {
		return fmt.Errorf("lobby: unknown arena %q", l.cfg.ArenaID)
	}
	go l.acceptLoop(ctx)
	t := l.deps.Clock.NewTicker(l.cfg.QueueTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, tk := range l.mm.Tickets() {
				_ = tk.Conn.Close()
			}
			l.wg.Wait()
			return nil
		case tk := <-l.joins:
			l.mm.Enqueue(tk)
			l.deps.Log.Info("queued", "name", tk.Name, "rating", int(tk.Rating.R), "queue", len(l.mm.Tickets()))
			l.sendStatus()
		case <-t.C():
			l.prune()
			for _, p := range l.mm.Match() {
				l.start(ctx, p)
			}
			l.sendStatus()
		}
	}
}

func (l *Lobby) acceptLoop(ctx context.Context) {
	for {
		c, err := l.deps.Transport.Accept(ctx)
		if err != nil {
			return
		}
		go l.handshake(ctx, c)
	}
}

func sanitizeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 16 {
		s = string(r[:16])
	}
	if s == "" {
		return "player"
	}
	return s
}

func (l *Lobby) handshake(ctx context.Context, c ports.Conn) {
	timer := time.NewTimer(l.cfg.HelloTimeout)
	defer timer.Stop()
	var b []byte
	select {
	case msg, ok := <-c.Recv():
		if !ok {
			return
		}
		b = msg
	case <-timer.C:
		_ = c.Close()
		return
	case <-ctx.Done():
		_ = c.Close()
		return
	}
	if wire.Type(b) == wire.MsgSpectate {
		l.spectate(c, b)
		return
	}
	h, err := wire.DecodeHello(b)
	if err != nil || h.Version != wire.Version {
		l.deps.Log.Warn("bad hello", "conn", c.ID(), "err", err, "version", h.Version)
		_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectVersion}))
		_ = c.Close()
		return
	}
	acct, greeting, err := l.identify(ctx, c, h)
	if err != nil {
		// Never log the Hello itself: it carries the secret.
		l.deps.Log.Warn("identify failed", "conn", c.ID(), "account", h.AccountID, "err", err)
		_ = c.Send(wire.EncodeReject(rejectCode(err)))
		_ = c.Close()
		return
	}
	if room := l.activeRoom(acct.ID); room != nil {
		if !room.Rejoin(acct.ID, c) {
			_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectInternal}))
			_ = c.Close()
			return
		}
		l.deps.Log.Info("rejoined", "account", acct.ID)
		return
	}
	if wait := acct.LockedUntil.Sub(l.deps.Clock.Now()); wait > 0 {
		_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectLocked, RetryAfter: uint32(math.Ceil(wait.Seconds()))}))
		_ = c.Close()
		return
	}
	select {
	case l.joins <- &matchmaking.Ticket{Token: acct.ID, Name: acct.Name, Rating: acct.Rating, Conn: c, Greeting: greeting}:
	case <-ctx.Done():
		_ = c.Close()
	}
}

// identify registers a new account or authenticates an existing one, and
// tells the client who it is (with the secret only on registration).
func (l *Lobby) identify(ctx context.Context, c ports.Conn, h wire.Hello) (domain.Account, []byte, error) {
	name := sanitizeName(h.Name)
	var (
		acct   domain.Account
		secret string
		err    error
	)
	if h.AccountID == "" {
		acct, secret, err = l.accounts.Register(ctx, name, peerIP(c))
	} else {
		acct, err = l.accounts.Authenticate(ctx, h.AccountID, h.Secret)
		if err == nil && acct.Name != name {
			acct.Name = name
			err = l.updateAccount(ctx, acct.ID, func(a *domain.Account) { a.Name = name })
		}
	}
	if err != nil {
		return domain.Account{}, nil, err
	}
	greeting := wire.EncodeAccount(wire.Account{
		AccountID: acct.ID, Secret: secret, Rating: int32(math.Round(acct.Rating.R)),
		RD: uint16(math.Round(acct.Rating.RD)), Games: uint32(acct.Games),
	})
	_ = c.Send(greeting)
	return acct, greeting, nil
}

func peerIP(c ports.Conn) string {
	if a, ok := c.(ports.PeerAddressed); ok {
		return a.RemoteAddr()
	}
	return "unknown"
}

// rejectCode maps an internal error to the fixed code the client sees.
func rejectCode(err error) wire.Reject {
	var rl accounts.ErrRateLimited
	switch {
	case errors.Is(err, accounts.ErrBadCredentials):
		return wire.Reject{Code: wire.RejectAuth}
	case errors.As(err, &rl):
		return wire.Reject{Code: wire.RejectRateLimited, RetryAfter: uint32(math.Ceil(rl.RetryAfter.Seconds()))}
	case errors.Is(err, accounts.ErrFull):
		return wire.Reject{Code: wire.RejectFull}
	default:
		return wire.Reject{Code: wire.RejectInternal}
	}
}

// prune drops queued players whose connection closed and answers pings.
func (l *Lobby) prune() {
	for _, tk := range append([]*matchmaking.Ticket(nil), l.mm.Tickets()...) {
	drain:
		for {
			select {
			case b, ok := <-tk.Conn.Recv():
				if !ok {
					l.mm.Remove(tk.Token)
					break drain
				}
				switch wire.Type(b) {
				case wire.MsgPing:
					if ts, err := wire.DecodeTimestamp(b); err == nil {
						_ = tk.Conn.Send(wire.EncodePong(ts))
					}
				case wire.MsgHello:
					// Our Account reply was lost; repeat it on the same connection.
					_ = tk.Conn.Send(tk.Greeting)
				}
			default:
				break drain
			}
		}
	}
}

func (l *Lobby) sendStatus() {
	tks := l.mm.Tickets()
	for _, tk := range tks {
		_ = tk.Conn.Send(wire.EncodeQueue(wire.Queue{
			Waiting: uint16(len(tks)),
			Needed:  uint16(2 * l.cfg.Matchmaking.MinTeam),
			Window:  uint16(math.Round(l.mm.Window(tk))),
		}))
	}
}

func (l *Lobby) start(ctx context.Context, p matchmaking.Plan) {
	l.matches++
	now := l.deps.Clock.Now()
	id := fmt.Sprintf("m%d-%d", now.Unix(), l.matches)
	seed := uint64(now.UnixNano()) ^ uint64(l.matches)<<32
	var seats []game.Seat
	ratings := map[string]domain.Rating{}
	next := uint16(1)
	for team, ts := range p.Teams {
		for _, tk := range ts {
			seats = append(seats, game.Seat{ID: next, Team: uint8(team), Name: tk.Name, Token: tk.Token, Conn: tk.Conn})
			ratings[tk.Token] = tk.Rating
			next++
		}
	}
	arenaID := arenaFor(l.cfg.ArenaID, l.matches)
	l.deps.Log.Info("match start", "match", id, "players", len(seats), "arena", arenaID)
	room := game.NewRoom(id, domain.ArenaByID(arenaID), seats, seed, l.cfg.Game)
	if l.deps.Metrics != nil {
		room.SetProbe(l.deps.Metrics)
		l.deps.Metrics.RoomStarted()
	}
	l.mu.Lock()
	for _, s := range seats {
		l.active[s.Token] = room
	}
	l.rooms[id] = room
	l.latest = id
	l.mu.Unlock()
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		res := room.Run(ctx, l.deps.Clock)
		l.finish(context.WithoutCancel(ctx), res, ratings, ctx.Err() != nil)
	}()
}

// updateAccount applies change to the current stored account, re-reading and
// retrying when another writer got there first (optimistic concurrency).
func (l *Lobby) updateAccount(ctx context.Context, id string, change func(*domain.Account)) error {
	for attempt := 0; ; attempt++ {
		a, ok, err := l.deps.Accounts.Get(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ports.ErrNotFound
		}
		change(&a)
		err = l.deps.Accounts.Update(ctx, a)
		retry := errors.Is(err, ports.ErrConflict) || errors.Is(err, ports.ErrRetryable)
		if !retry || attempt == 4 {
			return err
		}
	}
}

// matchEndCopies is how many times MatchEnd is sent; the client handles it
// idempotently.
const matchEndCopies = 3

// Dodge lockouts double per early exit: 1, 2, 4, 8, then 15 minutes.
func lockout(dodges int) time.Duration {
	d := time.Minute << min(max(dodges-1, 0), 4)
	return min(d, 15*time.Minute)
}

// finish settles a match. A completed match is rated; players who were gone
// at the end are rated as a loss whatever their team did and get a dodge
// penalty. A match abandoned by everyone is not rated at all: every leaver
// only gets the dodge penalty. A server shutdown changes nothing.
func (l *Lobby) finish(ctx context.Context, res game.Result, before map[string]domain.Rating, shutdown bool) {
	defer l.clearActive(res)
	if l.deps.Metrics != nil {
		defer l.deps.Metrics.RoomEnded()
	}
	after := map[string]domain.Rating{}
	rated := !shutdown && !res.EndedEarly
	if rated {
		var teams [2][]domain.Rating
		var tokens [2][]string
		for _, p := range res.Players {
			teams[p.Team] = append(teams[p.Team], before[p.Token])
			tokens[p.Team] = append(tokens[p.Team], p.Token)
		}
		comp := [2]domain.Rating{domain.TeamComposite(teams[0]), domain.TeamComposite(teams[1])}
		out := matchmaking.RateMatch(teams, res.Winner)
		for side := range out {
			for i, r := range out[side] {
				after[tokens[side][i]] = r
			}
		}
		for _, p := range res.Players {
			if p.Left {
				after[p.Token] = domain.UpdateRating(before[p.Token],
					[]domain.GameResult{{Opp: comp[1-p.Team], Score: 0}}, domain.GlickoTau)
			}
		}
	}
	now := l.deps.Clock.Now()
	for _, p := range res.Players {
		r, hasRating := after[p.Token]
		penalize := p.Left && !shutdown
		if !hasRating && !penalize {
			continue
		}
		won := !p.Left && res.Winner == int8(p.Team)
		err := l.updateAccount(ctx, p.Token, func(a *domain.Account) {
			if hasRating {
				a.Rating = r
				a.Games++
				if won {
					a.Wins++
				}
			}
			if penalize {
				a.Dodges++
				a.LockedUntil = now.Add(lockout(a.Dodges))
			}
		})
		if err != nil {
			l.deps.Log.Error("account store", "account", p.Token, "err", err)
		}
	}
	if _, err := l.deps.Replays.Save(ctx, res.Replay); err != nil {
		l.deps.Log.Error("replay store", "match", res.MatchID, "err", err)
	}
	for _, p := range res.Players {
		b, a := before[p.Token], before[p.Token]
		if r, ok := after[p.Token]; ok {
			a = r
		}
		end := wire.EncodeMatchEnd(wire.MatchEnd{
			Winner: res.Winner, Score: res.Score,
			RatingBefore: int32(math.Round(b.R)), RatingAfter: int32(math.Round(a.R)), RD: uint16(math.Round(a.RD)),
		})
		for range matchEndCopies { // datagram transports may drop one
			_ = p.Conn.Send(end)
		}
		_ = p.Conn.Close()
	}
	l.deps.Log.Info("match end", "match", res.MatchID, "winner", res.Winner, "score", res.Score,
		"ticks", res.Replay.FinalTick, "early", res.EndedEarly, "rated", rated)
}

func (l *Lobby) activeRoom(token string) *game.Room {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active[token]
}

func (l *Lobby) clearActive(res game.Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range res.Players {
		delete(l.active, p.Token)
	}
	delete(l.rooms, res.MatchID)
}

// spectate attaches a watcher to a live match: the one named, or the newest.
// Watching needs no account; the room delays what spectators see.
func (l *Lobby) spectate(c ports.Conn, b []byte) {
	m, err := wire.DecodeSpectate(b)
	if err != nil || m.Version != wire.Version {
		_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectVersion}))
		_ = c.Close()
		return
	}
	room := l.liveRoom(m.MatchID)
	if room == nil {
		_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectNoMatch}))
		_ = c.Close()
		return
	}
	if !room.Spectate(c) {
		_ = c.Send(wire.EncodeReject(wire.Reject{Code: wire.RejectFull}))
		_ = c.Close()
		return
	}
	l.deps.Log.Info("spectating", "conn", c.ID(), "match", room.ID)
}

func (l *Lobby) liveRoom(id string) *game.Room {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id != "" {
		return l.rooms[id]
	}
	if r := l.rooms[l.latest]; r != nil {
		return r
	}
	for _, r := range l.rooms {
		return r
	}
	return nil
}
