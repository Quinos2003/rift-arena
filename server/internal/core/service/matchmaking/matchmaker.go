// Package matchmaking groups queued players into rating-balanced teams and
// applies Glicko-2 updates when a match ends.
package matchmaking

import (
	"math"
	"sort"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Config tunes queue behaviour.
type Config struct {
	MinTeam     int     // smallest team size a match may start with
	MaxTeam     int     // largest team size
	BaseWindow  float64 // rating spread allowed at enqueue time
	WidenPerSec float64 // window growth per second waited
	MaxWindow   float64 // cap on the window
	FillWait    time.Duration
}

// DefaultConfig matches 3v3 to 8v8.
func DefaultConfig() Config {
	return Config{MinTeam: 3, MaxTeam: 8, BaseWindow: 100, WidenPerSec: 25, MaxWindow: 800, FillWait: 10 * time.Second}
}

// Ticket is one queued player.
type Ticket struct {
	Token  string
	Name   string
	Rating domain.Rating
	Since  time.Time
	Conn   ports.Conn
	// Greeting is the Account message sent at login, kept so it can be
	// repeated if the client re-sends Hello over a lossy transport.
	Greeting []byte
}

// Plan is a match ready to start. Teams[i] are the players on team i.
type Plan struct {
	Teams [2][]*Ticket
}

// Matchmaker holds the queue. Not safe for concurrent use.
type Matchmaker struct {
	cfg     Config
	clock   ports.Clock
	tickets []*Ticket
}

// New creates a matchmaker.
func New(cfg Config, clock ports.Clock) *Matchmaker {
	return &Matchmaker{cfg: cfg, clock: clock}
}

// Enqueue adds a ticket, replacing any existing ticket with the same token.
func (m *Matchmaker) Enqueue(t *Ticket) {
	m.Remove(t.Token)
	if t.Since.IsZero() {
		t.Since = m.clock.Now()
	}
	m.tickets = append(m.tickets, t)
}

// Remove drops a ticket by token and returns it.
func (m *Matchmaker) Remove(token string) *Ticket {
	for i, t := range m.tickets {
		if t.Token == token {
			m.tickets = append(m.tickets[:i], m.tickets[i+1:]...)
			return t
		}
	}
	return nil
}

// Tickets returns the current queue (oldest first).
func (m *Matchmaker) Tickets() []*Ticket { return m.tickets }

// Window is the rating spread a ticket accepts right now. Uncertain ratings
// (high RD) start wider since their true skill is unknown.
func (m *Matchmaker) Window(t *Ticket) float64 {
	waited := m.clock.Now().Sub(t.Since).Seconds()
	w := m.cfg.BaseWindow + m.cfg.WidenPerSec*waited + t.Rating.RD/2
	return math.Min(w, m.cfg.MaxWindow)
}

// Match forms as many matches as the queue allows. The oldest ticket anchors
// each search; candidates are everyone within the anchor's window whose own
// window also covers the anchor. A match takes the largest even group up to
// MaxTeam a side, but waits up to FillWait for a fuller lobby once MinTeam
// is reachable.
func (m *Matchmaker) Match() []Plan {
	var plans []Plan
	sort.SliceStable(m.tickets, func(i, j int) bool { return m.tickets[i].Since.Before(m.tickets[j].Since) })
	for i := 0; i < len(m.tickets); i++ {
		anchor := m.tickets[i]
		aw := m.Window(anchor)
		var cands []*Ticket
		for _, t := range m.tickets {
			d := math.Abs(t.Rating.R - anchor.Rating.R)
			if d <= aw && d <= m.Window(t) {
				cands = append(cands, t)
			}
		}
		perTeam := min(len(cands)/2, m.cfg.MaxTeam)
		if perTeam < m.cfg.MinTeam {
			continue
		}
		waited := m.clock.Now().Sub(anchor.Since)
		if perTeam < m.cfg.MaxTeam && waited < m.cfg.FillWait {
			continue
		}
		// Closest ratings to the anchor, anchor first.
		sort.SliceStable(cands, func(a, b int) bool {
			return math.Abs(cands[a].Rating.R-anchor.Rating.R) < math.Abs(cands[b].Rating.R-anchor.Rating.R)
		})
		chosen := cands[:perTeam*2]
		plans = append(plans, Balance(chosen))
		for _, t := range chosen {
			m.Remove(t.Token)
		}
		i = -1 // queue changed; rescan from the oldest
	}
	return plans
}

// Balance splits players into two teams with a snake draft by rating
// (A B B A A B B A ...), which keeps team averages close.
func Balance(players []*Ticket) Plan {
	sorted := append([]*Ticket(nil), players...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Rating.R > sorted[j].Rating.R })
	var p Plan
	for i, t := range sorted {
		team := 0
		if r := i % 4; r == 1 || r == 2 {
			team = 1
		}
		p.Teams[team] = append(p.Teams[team], t)
	}
	return p
}

// RateMatch returns new ratings after a match. Each player plays one game
// against the opposing team's composite rating. winner is 0, 1 or -1 (draw).
func RateMatch(teams [2][]domain.Rating, winner int8) [2][]domain.Rating {
	comp := [2]domain.Rating{domain.TeamComposite(teams[0]), domain.TeamComposite(teams[1])}
	var out [2][]domain.Rating
	for side := 0; side < 2; side++ {
		score := 0.5
		if winner == int8(side) {
			score = 1
		} else if winner == int8(1-side) {
			score = 0
		}
		for _, r := range teams[side] {
			out[side] = append(out[side], domain.UpdateRating(r, []domain.GameResult{{Opp: comp[1-side], Score: score}}, domain.GlickoTau))
		}
	}
	return out
}
