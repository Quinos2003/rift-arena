package domain

import "math"

// Glicko-2 (Glickman, 2013). Ratings are kept on the familiar 1500 scale and
// converted to the internal mu/phi scale for the update.
const (
	glickoScale   = 173.7178
	DefaultRating = 1500.0
	DefaultRD     = 350.0
	DefaultSigma  = 0.06
	GlickoTau     = 0.5
	glickoEps     = 1e-6
)

// Rating is a Glicko-2 rating: R (rating), RD (deviation), Sigma (volatility).
type Rating struct {
	R     float64 `json:"r"`
	RD    float64 `json:"rd"`
	Sigma float64 `json:"sigma"`
}

// NewRating returns the rating for an unrated player.
func NewRating() Rating { return Rating{R: DefaultRating, RD: DefaultRD, Sigma: DefaultSigma} }

// GameResult is one game against an opponent. Score is 1 win, 0.5 draw, 0 loss.
type GameResult struct {
	Opp   Rating
	Score float64
}

func glickoG(phi float64) float64 { return 1 / math.Sqrt(1+3*phi*phi/(math.Pi*math.Pi)) }

func glickoE(mu, muj, phij float64) float64 {
	return 1 / (1 + math.Exp(-glickoG(phij)*(mu-muj)))
}

// UpdateRating applies one rating period of results to p.
func UpdateRating(p Rating, results []GameResult, tau float64) Rating {
	mu := (p.R - DefaultRating) / glickoScale
	phi := p.RD / glickoScale
	if len(results) == 0 {
		phiStar := math.Sqrt(phi*phi + p.Sigma*p.Sigma)
		return Rating{R: p.R, RD: math.Min(phiStar*glickoScale, DefaultRD), Sigma: p.Sigma}
	}
	var vInv, sum float64
	for _, r := range results {
		muj := (r.Opp.R - DefaultRating) / glickoScale
		phij := r.Opp.RD / glickoScale
		g := glickoG(phij)
		e := glickoE(mu, muj, phij)
		vInv += g * g * e * (1 - e)
		sum += g * (r.Score - e)
	}
	v := 1 / vInv
	delta := v * sum

	a := math.Log(p.Sigma * p.Sigma)
	f := func(x float64) float64 {
		ex := math.Exp(x)
		num := ex * (delta*delta - phi*phi - v - ex)
		den := 2 * (phi*phi + v + ex) * (phi*phi + v + ex)
		return num/den - (x-a)/(tau*tau)
	}
	A := a
	var B float64
	if delta*delta > phi*phi+v {
		B = math.Log(delta*delta - phi*phi - v)
	} else {
		k := 1.0
		for f(a-k*tau) < 0 {
			k++
		}
		B = a - k*tau
	}
	fA, fB := f(A), f(B)
	for math.Abs(B-A) > glickoEps {
		C := A + (A-B)*fA/(fB-fA)
		fC := f(C)
		if fC*fB <= 0 {
			A, fA = B, fB
		} else {
			fA /= 2
		}
		B, fB = C, fC
	}
	sigma := math.Exp(A / 2)
	phiStar := math.Sqrt(phi*phi + sigma*sigma)
	phiNew := 1 / math.Sqrt(1/(phiStar*phiStar)+1/v)
	muNew := mu + phiNew*phiNew*sum
	return Rating{R: muNew*glickoScale + DefaultRating, RD: phiNew * glickoScale, Sigma: sigma}
}

// TeamComposite collapses a team into one opponent: mean rating and the
// root-mean-square deviation. Used to rate team games as one game each.
func TeamComposite(team []Rating) Rating {
	if len(team) == 0 {
		return NewRating()
	}
	var r, rd2, s float64
	for _, t := range team {
		r += t.R
		rd2 += t.RD * t.RD
		s += t.Sigma
	}
	n := float64(len(team))
	return Rating{R: r / n, RD: math.Sqrt(rd2 / n), Sigma: s / n}
}
