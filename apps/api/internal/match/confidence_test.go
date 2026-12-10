package match

import (
	"fmt"
	"testing"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/geo/geotest"
)

// proposedConfidence is config.Default().Confidence with the change proposed
// in the phase 2 report: the trigram prior goes from 0.60 to 0.40, so that a
// lone fuzzy match with neutral similarity and no region is hidden.
func proposedConfidence() config.Confidence {
	c := config.Default().Confidence
	priors := make(map[string]float64, len(c.Priors))
	for k, v := range c.Priors {
		priors[k] = v
	}
	priors[MethodTrigram] = 0.40
	c.Priors = priors
	return c
}

// The three rules the spec sets for the defaults, plus the cases around
// them. Region evidence 0.955 is target+gazetteer agreement (see geo).
var routingCases = []struct {
	name string
	e    Evidence
	want string
}{
	{"manual match approves", Evidence{Method: MethodManual, Similarity: 1, SourceCount: 1}, StatusApproved},
	{"manual match approves even with a conflicting region", Evidence{Method: MethodManual, Similarity: 1, RegionEvidence: -0.955, SourceCount: 1}, StatusApproved},
	{"lone trigram, sim 0.5, no region stays hidden", Evidence{Method: MethodTrigram, Similarity: 0.5, SourceCount: 1}, StatusHidden},
	{"lone trigram at the 0.45 floor stays hidden", Evidence{Method: MethodTrigram, Similarity: 0.45, SourceCount: 1}, StatusHidden},
	{"alias with matching region approves", Evidence{Method: MethodAlias, Similarity: 1, RegionEvidence: 0.955, SourceCount: 1}, StatusApproved},
	{"alias with target-only region approves", Evidence{Method: MethodAlias, Similarity: 1, RegionEvidence: 0.85, SourceCount: 1}, StatusApproved},
	{"alias without region approves", Evidence{Method: MethodAlias, Similarity: 1, SourceCount: 1}, StatusApproved},
	{"strong trigram with region goes to review", Evidence{Method: MethodTrigram, Similarity: 0.9, RegionEvidence: 0.955, SourceCount: 1}, StatusReview},
	{"trigram with region at neutral similarity goes to review", Evidence{Method: MethodTrigram, Similarity: 0.5, RegionEvidence: 0.85, SourceCount: 1}, StatusReview},
	// Not a spec rule: a near-exact name in another city is left to a human.
	{"strong trigram in another city goes to review", Evidence{Method: MethodTrigram, Similarity: 0.9, RegionEvidence: -0.955, SourceCount: 1}, StatusReview},
	{"weak trigram in another city stays hidden", Evidence{Method: MethodTrigram, Similarity: 0.6, RegionEvidence: -0.955, SourceCount: 1}, StatusHidden},
	{"claude exact match with region approves", Evidence{Method: MethodClaude, Similarity: 1, RegionEvidence: 0.955, SourceCount: 1}, StatusApproved},
	{"ollama neutral, no region goes to review", Evidence{Method: MethodOllama, Similarity: 0.5, SourceCount: 1}, StatusReview},
}

func TestConfidenceRoutingWithProposedDefaults(t *testing.T) {
	cur, prop := config.Default().Confidence, proposedConfidence()
	for _, c := range routingCases {
		t.Run(c.name, func(t *testing.T) {
			p := Confidence(prop, c.e)
			t.Logf("current %.4f (%s) -> proposed %.4f (%s)", Confidence(cur, c.e), Route(cur, Confidence(cur, c.e)), p, Route(prop, p))
			if got := Route(prop, p); got != c.want {
				t.Fatalf("confidence %.4f routes to %s, want %s", p, got, c.want)
			}
		})
	}
}

func TestCurrentDefaultsFailTheLoneTrigramRule(t *testing.T) {
	// Evidence for the proposal: with config.Default() a lone trigram match
	// (similarity 0.5, no region, one source) lands in the review queue.
	c := config.Default().Confidence
	e := Evidence{Method: MethodTrigram, Similarity: 0.5, SourceCount: 1}
	conf := Confidence(c, e)
	t.Logf("config.Default(): lone trigram z=%.4f confidence=%.4f route=%s", Z(c, e), conf, Route(c, conf))
	if c.Priors[MethodTrigram] == 0.60 && c.Weights.Bias == 0 && Route(c, conf) != StatusReview {
		t.Fatalf("expected the current defaults to route it to review, got %s", Route(c, conf))
	}
}

func TestConfidenceFormula(t *testing.T) {
	c := config.Confidence{
		Priors:  map[string]float64{"alias": 0.9},
		Weights: config.ConfidenceWeights{Bias: -1, Prior: 1, Similarity: 2, Region: 0.6, Sources: 0.35, Agreement: 0.8},
	}
	e := Evidence{Method: "alias", Similarity: 0.75, RegionEvidence: 0.5, SourceCount: 3, Agreement: true}
	// -1 + ln(9) + 2*0.25 + 0.6*0.5 + 0.35*ln(4) + 0.8
	want := -1 + 2.1972245773 + 0.5 + 0.3 + 0.35*1.3862943611 + 0.8
	if got := Z(c, e); fmt.Sprintf("%.6f", got) != fmt.Sprintf("%.6f", want) {
		t.Fatalf("Z = %.6f, want %.6f", got, want)
	}
	if got := Z(c, Evidence{Method: "unknown", Similarity: 0.5}); got != -1 {
		t.Fatalf("unknown method: Z = %v, want bias only", got)
	}
	if got := Confidence(c, e); got < 0 || got > 1 || got != float64(int(got*1e4+0.5))/1e4 {
		t.Fatalf("confidence %v not in 0..1 or not rounded to 4 places", got)
	}
}

func TestRouteBoundaries(t *testing.T) {
	c := config.Default().Confidence
	for conf, want := range map[float64]string{
		1: StatusApproved, 0.85: StatusApproved, 0.8499: StatusReview, 0.5: StatusReview,
		0.4999: StatusHidden, 0: StatusHidden,
	} {
		if got := Route(c, conf); got != want {
			t.Errorf("Route(%v) = %s, want %s", conf, got, want)
		}
	}
}

func TestRegionEvidence(t *testing.T) {
	g := geotest.Seeded(t)
	id := func(n string) int64 { return geotest.ID(t, g, n) }
	cases := []struct {
		item, rest string
		want       float64
	}{
		{"Koramangala", "Koramangala", 0.9},
		{"Bengaluru", "Koramangala", 0.9},
		{"Koramangala", "Bengaluru", 0.9},
		{"Koramangala", "Indiranagar", 0.45},
		{"Koramangala", "Banjara Hills", -0.9},
		{"Bengaluru", "Hyderabad", -0.9},
		{"India", "Hyderabad", 0.9},
	}
	for _, c := range cases {
		if got := RegionEvidence(g, id(c.item), 0.9, id(c.rest)); got != c.want {
			t.Errorf("RegionEvidence(%s, %s) = %v, want %v", c.item, c.rest, got, c.want)
		}
	}
	if RegionEvidence(g, 0, 0.9, id("Bengaluru")) != 0 || RegionEvidence(g, id("Bengaluru"), 0.9, 0) != 0 {
		t.Error("unknown region must give 0")
	}
}
