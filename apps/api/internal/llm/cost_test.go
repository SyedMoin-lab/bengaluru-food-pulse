package llm

import (
	"math"
	"testing"

	"bengaluru-food-pulse/api/internal/db"
)

var haiku = db.ModelPrice{
	Model: "claude-haiku-5-5", InputPerMTok: 0.10, OutputPerMTok: 0.50, CacheWritePerMTok: 0.125,
	CacheReadPerMTok: 0.01, BatchDiscount: 0.5, LongContextThreshold: 100000, LongContextMultiplier: 5,
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestEstimateInputTokens(t *testing.T) {
	for in, want := range map[int]int{0: 0, 1: 1, 3: 1, 4: 2, 3000: 1000, 3001: 1001} {
		if got := EstimateInputTokens(in); got != want {
			t.Errorf("EstimateInputTokens(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestCostUSD(t *testing.T) {
	cases := []struct {
		name    string
		u       Usage
		batched bool
		want    float64
	}{
		// 1000 in * 0.10 + 200 out * 0.50 = 100 + 100 = 200 per 1e6 => 0.0002
		{"plain", Usage{InputTokens: 1000, OutputTokens: 200}, false, 0.0002},
		// 100*0.10 + 800*0.01 + 200*0.50 = 10 + 8 + 100 = 118 => 0.000118
		{"cache read", Usage{InputTokens: 100, CacheReadTokens: 800, OutputTokens: 200}, false, 0.000118},
		// 100*0.10 + 800*0.125 + 200*0.50 = 10 + 100 + 100 = 210 => 0.00021
		{"cache write", Usage{InputTokens: 100, CacheWriteTokens: 800, OutputTokens: 200}, false, 0.00021},
		// plain * 0.5
		{"batched", Usage{InputTokens: 1000, OutputTokens: 200}, true, 0.0001},
		// batched + cached: 118 * 0.5 = 59 => 0.000059
		{"batched cached", Usage{InputTokens: 100, CacheReadTokens: 800, OutputTokens: 200}, true, 0.000059},
		// 120000 in -> long context 5x: (120000*0.10 + 100*0.50) * 5 = (12000+50)*5 = 60250 => 0.06025
		{"long context", Usage{InputTokens: 120000, OutputTokens: 100}, false, 0.06025},
		// threshold counts cache tokens too: 50k in + 60k read
		{"long context via cache", Usage{InputTokens: 50000, CacheReadTokens: 60000}, false, (50000*0.10 + 60000*0.01) * 5 / 1e6},
		// exactly at threshold is not long
		{"at threshold", Usage{InputTokens: 100000}, false, 0.01},
		// long + batch stack: 0.06025 * 0.5
		{"long batched", Usage{InputTokens: 120000, OutputTokens: 100}, true, 0.030125},
	}
	for _, c := range cases {
		if got := CostUSD(haiku, c.u, c.batched); !near(got, c.want) {
			t.Errorf("%s: CostUSD = %.9f, want %.9f", c.name, got, c.want)
		}
	}
}

func TestEstimateCostUSD(t *testing.T) {
	// 3000 est tokens at the cache-write rate (0.125) + 200 * 0.50 = 375 + 100 = 475 => 0.000475
	if got := EstimateCostUSD(haiku, 3000, 200, false); !near(got, 0.000475) {
		t.Errorf("plain estimate = %.9f", got)
	}
	if got := EstimateCostUSD(haiku, 3000, 200, true); !near(got, 0.0002375) {
		// 0.0002375 rounds up to 6 places => 0.000238
		if !near(got, 0.000238) {
			t.Errorf("batched estimate = %.9f", got)
		}
	}
	// long context: 200000*0.125 + 200*0.5 = 25000 + 100 = 25100 * 5 = 125500 => 0.1255
	if got := EstimateCostUSD(haiku, 200000, 200, false); !near(got, 0.1255) {
		t.Errorf("long estimate = %.9f", got)
	}
	// The estimate covers the worst settled cost for the same tokens.
	u := Usage{CacheWriteTokens: 3000, OutputTokens: 200}
	if CostUSD(haiku, u, false) > EstimateCostUSD(haiku, 3000, 200, false) {
		t.Error("estimate below worst-case cost")
	}
}
