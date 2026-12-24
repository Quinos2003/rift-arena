package matchmaking

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

type fakeClock struct{ now time.Time }

func (f *fakeClock) Now() time.Time                       { return f.now }
func (f *fakeClock) NewTicker(time.Duration) ports.Ticker { panic("unused") }

func ticket(i int, r float64, since time.Time) *Ticket {
	return &Ticket{Token: fmt.Sprint("t", i), Rating: domain.Rating{R: r, RD: 50, Sigma: 0.06}, Since: since}
}

func TestMatchesSixCloseRatedPlayersAfterFillWait(t *testing.T) {
	clk := &fakeClock{now: time.Unix(0, 0)}
	m := New(DefaultConfig(), clk)
	for i := 0; i < 6; i++ {
		m.Enqueue(ticket(i, 1500+float64(i)*10, clk.now))
	}
	if plans := m.Match(); len(plans) != 0 {
		t.Fatal("3v3 should wait for a fuller lobby first")
	}
	clk.now = clk.now.Add(11 * time.Second)
	plans := m.Match()
	if len(plans) != 1 || len(plans[0].Teams[0]) != 3 || len(plans[0].Teams[1]) != 3 {
		t.Fatalf("plans %+v", plans)
	}
	if len(m.Tickets()) != 0 {
		t.Fatal("matched tickets must leave the queue")
	}
}

func TestFullLobbyStartsImmediately(t *testing.T) {
	clk := &fakeClock{now: time.Unix(0, 0)}
	m := New(DefaultConfig(), clk)
	for i := 0; i < 17; i++ {
		m.Enqueue(ticket(i, 1500, clk.now))
	}
	plans := m.Match()
	if len(plans) != 1 || len(plans[0].Teams[0]) != 8 {
		t.Fatalf("want one 8v8, got %d plans", len(plans))
	}
	if len(m.Tickets()) != 1 {
		t.Fatalf("one player left over, got %d", len(m.Tickets()))
	}
}

func TestRatingWindowSeparatesSkillsThenWidens(t *testing.T) {
	clk := &fakeClock{now: time.Unix(0, 0)}
	cfg := DefaultConfig()
	cfg.MinTeam, cfg.MaxTeam = 1, 1
	m := New(cfg, clk)
	m.Enqueue(ticket(1, 1200, clk.now))
	m.Enqueue(ticket(2, 1800, clk.now))
	if len(m.Match()) != 0 {
		t.Fatal("600 points apart should not match at once")
	}
	clk.now = clk.now.Add(30 * time.Second) // window 100+750+25 capped 800
	if len(m.Match()) != 1 {
		t.Fatal("window should widen with wait time")
	}
}

func TestBalanceKeepsTeamAveragesClose(t *testing.T) {
	var ps []*Ticket
	for i, r := range []float64{2000, 1900, 1800, 1700, 1600, 1500, 1400, 1300} {
		ps = append(ps, ticket(i, r, time.Time{}))
	}
	p := Balance(ps)
	avg := func(ts []*Ticket) float64 {
		s := 0.0
		for _, t := range ts {
			s += t.Rating.R
		}
		return s / float64(len(ts))
	}
	if d := math.Abs(avg(p.Teams[0]) - avg(p.Teams[1])); d > 1 {
		t.Fatalf("team averages differ by %.1f", d)
	}
}

func TestRateMatchMovesWinnersUpLosersDown(t *testing.T) {
	r := domain.NewRating()
	out := RateMatch([2][]domain.Rating{{r, r, r}, {r, r, r}}, 0)
	for _, w := range out[0] {
		if w.R <= r.R || w.RD >= r.RD {
			t.Fatalf("winner %+v", w)
		}
	}
	for _, l := range out[1] {
		if l.R >= r.R {
			t.Fatalf("loser %+v", l)
		}
	}
	draw := RateMatch([2][]domain.Rating{{r}, {r}}, -1)
	if math.Abs(draw[0][0].R-r.R) > 1e-9 {
		t.Fatalf("draw moved rating: %+v", draw[0][0])
	}
}
