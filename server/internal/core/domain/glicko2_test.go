package domain

import (
	"math"
	"testing"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// The worked example from Glickman's "Example of the Glicko-2 system".
func TestGlicko2PaperExample(t *testing.T) {
	p := Rating{R: 1500, RD: 200, Sigma: 0.06}
	got := UpdateRating(p, []GameResult{
		{Opp: Rating{R: 1400, RD: 30, Sigma: 0.06}, Score: 1},
		{Opp: Rating{R: 1550, RD: 100, Sigma: 0.06}, Score: 0},
		{Opp: Rating{R: 1700, RD: 300, Sigma: 0.06}, Score: 0},
	}, GlickoTau)
	if !near(got.R, 1464.06, 0.01) || !near(got.RD, 151.52, 0.01) || !near(got.Sigma, 0.05999, 0.00001) {
		t.Fatalf("got %+v", got)
	}
}

func TestGlicko2InactivityGrowsRD(t *testing.T) {
	p := Rating{R: 1600, RD: 100, Sigma: 0.06}
	got := UpdateRating(p, nil, GlickoTau)
	if got.R != p.R || got.RD <= p.RD {
		t.Fatalf("got %+v", got)
	}
}

func TestGlicko2WinRaisesLossLowers(t *testing.T) {
	p := NewRating()
	opp := NewRating()
	win := UpdateRating(p, []GameResult{{Opp: opp, Score: 1}}, GlickoTau)
	loss := UpdateRating(p, []GameResult{{Opp: opp, Score: 0}}, GlickoTau)
	draw := UpdateRating(p, []GameResult{{Opp: opp, Score: 0.5}}, GlickoTau)
	if !(win.R > p.R && loss.R < p.R && near(draw.R, p.R, 1e-6)) {
		t.Fatalf("win %v loss %v draw %v", win.R, loss.R, draw.R)
	}
	if !near(win.R-p.R, p.R-loss.R, 1e-6) {
		t.Fatal("symmetric games should move ratings symmetrically")
	}
}

func TestTeamComposite(t *testing.T) {
	c := TeamComposite([]Rating{{R: 1400, RD: 30, Sigma: 0.06}, {R: 1600, RD: 40, Sigma: 0.06}})
	if c.R != 1500 || !near(c.RD, math.Sqrt((900+1600)/2.0), 1e-9) {
		t.Fatalf("got %+v", c)
	}
}
