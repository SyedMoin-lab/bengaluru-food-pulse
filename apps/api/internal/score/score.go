// Package score turns weighted mentions into a restaurant score: a weighted
// mean on 0-5, shrunk toward the city mean, with an 80% bootstrap interval
// and the effective number of mentions.
package score

import (
	"math"
	"math/rand/v2"
	"sort"
	"time"
)

// Factors are the parts of a mention's weight; Weight multiplies them.
type Factors struct {
	Resolution float64 `json:"resolution"` // how sure we are the mention means this restaurant
	Extraction float64 `json:"extraction"` // the model's confidence in its reading
	FirstHand  float64 `json:"first_hand"` // 1 first-hand, 0.5 hearsay, 0.3 a question
	Promo      float64 `json:"promo"`      // 0.1 when promotional, else 1
	Duplicate  float64 `json:"duplicate"`  // 0 for a copy of an earlier post, else 1
	AuthorCap  float64 `json:"author_cap"` // 1, 0.5, 0.25 for an author's 1st, 2nd, 3rd+ mention
	Recency    float64 `json:"recency"`    // 0.5 ^ (age / 12 months)
}

// Weight is the product of the factors.
func (f Factors) Weight() float64 {
	return f.Resolution * f.Extraction * f.FirstHand * f.Promo * f.Duplicate * f.AuthorCap * f.Recency
}

// HalfLife is the recency half-life.
const HalfLife = 365 * 24 * time.Hour

// Recency is 0.5^(age/HalfLife); future dates count as new.
func Recency(posted, now time.Time) float64 {
	age := now.Sub(posted)
	if age < 0 {
		age = 0
	}
	return math.Pow(0.5, float64(age)/float64(HalfLife))
}

// AuthorCaps gives each mention its author-cap factor: in time order, an
// author's first mention of a restaurant weighs 1, the second 0.5, the rest
// 0.25. authors[i] is the (hashed) author of mention i; empty authors are
// never capped.
func AuthorCaps(authors []string, times []time.Time) []float64 {
	idx := make([]int, len(authors))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return times[idx[a]].Before(times[idx[b]]) })
	seen := map[string]int{}
	out := make([]float64, len(authors))
	for _, i := range idx {
		a := authors[i]
		if a == "" {
			out[i] = 1
			continue
		}
		switch seen[a] {
		case 0:
			out[i] = 1
		case 1:
			out[i] = 0.5
		default:
			out[i] = 0.25
		}
		seen[a]++
	}
	return out
}

// Point is one mention's rating (0-5) and weight.
type Point struct {
	Rating float64
	Weight float64
}

// Result is a restaurant's score.
type Result struct {
	Score    *float64 `json:"score"` // nil when there is not enough data
	Low      *float64 `json:"low"`   // 10th percentile of the bootstrap
	High     *float64 `json:"high"`  // 90th percentile
	Raw      *float64 `json:"raw"`   // weighted mean before shrinkage
	NEff     float64  `json:"n_eff"`
	Mentions int      `json:"mentions"`
	Badge    string   `json:"badge"` // "", "low evidence", "not enough data"
}

// K is the shrinkage strength: the city mean counts as K mentions.
const K = 5

// NEff is the effective number of mentions, (sum w)^2 / sum w^2.
func NEff(ps []Point) float64 {
	var s, s2 float64
	for _, p := range ps {
		s += p.Weight
		s2 += p.Weight * p.Weight
	}
	if s2 == 0 {
		return 0
	}
	return s * s / s2
}

// Shrunk is (sum w*r + K*prior) / (sum w + K).
func Shrunk(ps []Point, prior float64) float64 {
	var num, den float64
	for _, p := range ps {
		num += p.Weight * p.Rating
		den += p.Weight
	}
	return (num + K*prior) / (den + K)
}

// WeightedMean of the ratings; ok is false when the weights sum to 0.
func WeightedMean(ps []Point) (float64, bool) {
	var num, den float64
	for _, p := range ps {
		num += p.Weight * p.Rating
		den += p.Weight
	}
	if den == 0 {
		return 0, false
	}
	return num / den, true
}

// Score scores one restaurant. prior is the city mean; rng drives the
// bootstrap (1000 resamples of the mentions, with replacement).
func Score(ps []Point, prior float64, rng *rand.Rand) Result {
	var live []Point
	for _, p := range ps {
		if p.Weight > 0 {
			live = append(live, p)
		}
	}
	r := Result{Mentions: len(live), NEff: round(NEff(live), 2)}
	switch {
	case r.NEff < 2:
		r.Badge = "not enough data"
		return r
	case r.NEff < 5:
		r.Badge = "low evidence"
	}
	raw, _ := WeightedMean(live)
	s := Shrunk(live, prior)
	const n = 1000
	boot := make([]float64, n)
	sample := make([]Point, len(live))
	for i := range boot {
		for j := range sample {
			sample[j] = live[rng.IntN(len(live))]
		}
		boot[i] = Shrunk(sample, prior)
	}
	sort.Float64s(boot)
	lo, hi := boot[n/10], boot[n*9/10]
	r.Score, r.Raw = ptr(round(s, 2)), ptr(round(raw, 2))
	r.Low, r.High = ptr(round(lo, 2)), ptr(round(hi, 2))
	return r
}

func ptr(v float64) *float64 { return &v }

func round(v float64, d int) float64 {
	p := math.Pow(10, float64(d))
	return math.Round(v*p) / p
}
