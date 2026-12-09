package score

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestAuthorCapsInTimeOrder(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	got := AuthorCaps([]string{"a", "a", "b", "a", "a", ""}, []time.Time{day(5), day(1), day(2), day(3), day(9), day(1)})
	want := []float64{0.25, 1, 1, 0.5, 0.25, 1}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("caps = %v, want %v", got, want)
		}
	}
}

func TestRecencyHalfLife(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if r := Recency(now.Add(-HalfLife), now); math.Abs(r-0.5) > 1e-9 {
		t.Fatalf("one half-life = %v", r)
	}
	if Recency(now.Add(time.Hour), now) != 1 {
		t.Fatal("future post must count as new")
	}
}

func TestWeightMultipliesFactors(t *testing.T) {
	f := Factors{Resolution: 0.9, Extraction: 0.8, FirstHand: 1, Promo: 0.1, Duplicate: 1, AuthorCap: 0.5, Recency: 1}
	if w := f.Weight(); math.Abs(w-0.036) > 1e-12 {
		t.Fatalf("weight = %v", w)
	}
	f.Duplicate = 0
	if f.Weight() != 0 {
		t.Fatal("a duplicate must weigh 0")
	}
}

func TestShrinkageAndNEff(t *testing.T) {
	ps := []Point{{5, 1}, {5, 1}, {5, 1}, {5, 1}, {5, 1}}
	if got := Shrunk(ps, 3); got != 4 { // (25 + 5*3) / (5 + 5)
		t.Fatalf("shrunk = %v", got)
	}
	if got := NEff(ps); got != 5 {
		t.Fatalf("n_eff = %v", got)
	}
	if got := NEff([]Point{{4, 1}, {4, 0.01}}); got > 1.03 {
		t.Fatalf("one heavy mention should give n_eff near 1, got %v", got)
	}
}

func TestScoreBadgesAndInterval(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	if r := Score([]Point{{5, 1}}, 3, rng); r.Score != nil || r.Badge != "not enough data" {
		t.Fatalf("one mention: %+v", r)
	}
	r := Score([]Point{{5, 1}, {4, 1}, {3, 1}}, 3, rng)
	if r.Badge != "low evidence" || r.Score == nil {
		t.Fatalf("three mentions: %+v", r)
	}
	var ps []Point
	for i := range 20 {
		ps = append(ps, Point{float64(3 + i%3), 1})
	}
	r = Score(ps, 3, rng)
	if r.Badge != "" || *r.Low > *r.Score || *r.Score > *r.High {
		t.Fatalf("interval does not contain the score: %+v", r)
	}
}
