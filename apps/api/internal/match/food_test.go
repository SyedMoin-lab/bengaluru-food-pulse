package match

import (
	"strings"
	"testing"

	"bengaluru-food-pulse/api/internal/pipeline"
)

func TestScoreFood(t *testing.T) {
	cases := []struct {
		text    string
		score   float64
		related bool
		terms   string
	}{
		{"Best biryani in Kormangala?", 0.5, true, "biryani"},
		{"Where to eat dinner near HSR?", 0.7, true, "dinner,where to eat"},
		{"Masala dosa and filter coffee at a darshini", 1, true, "darshini,filter coffee,masala dosa"},
		{"Any dinner recommendations?", 0.4, false, "dinner,recommendations"},
		{"Chinese New Year traffic", 0.2, false, "chinese"},
		{"Traffic on ORR is terrible today", 0, false, ""},
		{"BIRYANI biryani Biryani", 0.5, true, "biryani"},
		{"Café hopping", 0.5, true, "cafe"},
	}
	for _, c := range cases {
		f := ScoreFood(pipeline.Tokenize(c.text))
		if f.Score != c.score || f.Related != c.related || strings.Join(f.Terms, ",") != c.terms {
			t.Errorf("ScoreFood(%q) = %v/%v/%q, want %v/%v/%q", c.text, f.Score, f.Related, f.Terms, c.score, c.related, c.terms)
		}
	}
	f := ScoreFood(pipeline.Tokenize("ghee roast and neer dosa, then more ghee roast"))
	if len(f.Dishes) != 3 || f.Dishes[0].Dish != "ghee roast" || f.Dishes[1].Dish != "neer dosa" {
		t.Errorf("dish hits = %+v", f.Dishes)
	}
}

func TestEnrichReason(t *testing.T) {
	food := ScoreFood(pipeline.Tokenize("best biryani and dosa places"))
	notFood := ScoreFood(pipeline.Tokenize("metro timings this week"))
	cases := []struct {
		name     string
		f        FoodResult
		best     float64
		words    int
		dup      bool
		wantPref string
	}{
		{"food, no rule match", food, 0, 10, false, "food_related;no_rule_match;terms="},
		{"food, rule match below approve", food, 0.7, 10, false, "food_related;rule_match_below_approve;terms="},
		{"food, confident rule match", food, 0.9, 10, false, ""},
		{"food, exactly approve_at", food, 0.85, 10, false, ""},
		{"not food", notFood, 0, 10, false, ""},
		{"too short", food, 0, 2, false, ""},
		{"duplicate", food, 0, 10, true, ""},
	}
	for _, c := range cases {
		got := EnrichReason(c.f, c.best, 0.85, c.words, c.dup)
		if (c.wantPref == "" && got != "") || (c.wantPref != "" && !strings.HasPrefix(got, c.wantPref)) {
			t.Errorf("%s: EnrichReason = %q, want prefix %q", c.name, got, c.wantPref)
		}
	}
	if got := EnrichReason(food, 0, 0.85, 10, false); got != "food_related;no_rule_match;terms=biryani,dosa" {
		t.Errorf("reason = %q", got)
	}
}
