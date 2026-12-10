package match

import (
	"math"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/geo"
)

// Mention methods (mentions.method, extractions.method).
const (
	MethodManual  = "manual"
	MethodAlias   = "alias"
	MethodClaude  = "claude"
	MethodOllama  = "ollama"
	MethodTrigram = "trigram"
)

// Review statuses (mentions.review_status).
const (
	StatusApproved = "approved"
	StatusReview   = "review"
	StatusHidden   = "hidden"
	StatusRejected = "rejected"
)

// Evidence is the input of the confidence formula for one mention.
type Evidence struct {
	Method string `json:"method"`
	// Similarity of the matched text to the restaurant name, 0..1 (1 for an
	// exact alias hit; 0.5 is neutral).
	Similarity float64 `json:"similarity"`
	// RegionEvidence is -1..1: +strength when the item's region and the
	// restaurant's region are compatible, -strength when they conflict, 0
	// when either is unknown (see RegionEvidence).
	RegionEvidence float64 `json:"region_evidence"`
	// SourceCount is the number of distinct items mentioning the restaurant,
	// this one included (duplicates count once).
	SourceCount int `json:"source_count"`
	// Agreement: two different methods found this restaurant in this item.
	Agreement bool `json:"agreement"`
}

func logit(p float64) float64 {
	p = math.Min(0.999, math.Max(0.001, p))
	return math.Log(p / (1 - p))
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }

// Z is the logistic input:
//
//	z = bias + w_prior*logit(prior[method]) + w_similarity*(similarity - 0.5)
//	    + w_region*region_evidence + w_sources*ln(1 + source_count)
//	    + w_agreement*agreement
//
// An unknown method has prior 0.5 (logit 0).
func Z(c config.Confidence, e Evidence) float64 {
	w := c.Weights
	prior, ok := c.Priors[e.Method]
	if !ok {
		prior = 0.5
	}
	agree := 0.0
	if e.Agreement {
		agree = 1
	}
	return w.Bias + w.Prior*logit(prior) + w.Similarity*(e.Similarity-0.5) + w.Region*e.RegionEvidence +
		w.Sources*math.Log1p(float64(max(0, e.SourceCount))) + w.Agreement*agree
}

// Confidence = 1 / (1 + e^-z), rounded to 4 decimals (stored as real).
func Confidence(c config.Confidence, e Evidence) float64 {
	return round4(1 / (1 + math.Exp(-Z(c, e))))
}

// Route maps a confidence to a review status: approved at or above
// approve_at, review at or above review_at, hidden below.
func Route(c config.Confidence, conf float64) string {
	switch {
	case conf >= c.ApproveAt:
		return StatusApproved
	case conf >= c.ReviewAt:
		return StatusReview
	default:
		return StatusHidden
	}
}

func statusRank(s string) int {
	switch s {
	case StatusApproved:
		return 2
	case StatusReview:
		return 1
	default:
		return 0
	}
}

// RegionEvidence compares an item's region with a restaurant's region:
//
//   - either unknown: 0;
//   - same region, or one contains the other: +itemStrength;
//   - different regions inside the same city (two localities): +itemStrength/2;
//   - otherwise (different cities): -itemStrength.
func RegionEvidence(g *geo.Gazetteer, itemRegion int64, itemStrength float64, restaurantRegion int64) float64 {
	if g == nil || itemRegion == 0 || restaurantRegion == 0 || itemStrength <= 0 {
		return 0
	}
	if g.Related(itemRegion, restaurantRegion) {
		return itemStrength
	}
	if lca := g.LCA(itemRegion, restaurantRegion); lca != 0 && g.CityOf(lca) == lca {
		return itemStrength / 2
	}
	return -itemStrength
}

// regionCompat ranks a restaurant region for an item region: 2 compatible,
// 1 unknown on either side, 0 conflicting.
func regionCompat(g *geo.Gazetteer, itemRegion, restaurantRegion int64) int {
	if g == nil || itemRegion == 0 || restaurantRegion == 0 {
		return 1
	}
	if RegionEvidence(g, itemRegion, 1, restaurantRegion) > 0 {
		return 2
	}
	return 0
}
