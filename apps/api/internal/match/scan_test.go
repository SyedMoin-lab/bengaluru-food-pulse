package match

import (
	"context"
	"testing"

	"bengaluru-food-pulse/api/internal/geo/geotest"
	"bengaluru-food-pulse/api/internal/pipeline"
)

func TestScanAliasWithoutDatabase(t *testing.T) {
	g := geotest.Seeded(t)
	blr, wf := geotest.ID(t, g, "Bengaluru"), geotest.ID(t, g, "Whitefield")
	ix := NewIndex([]Restaurant{
		{ID: 1, Name: "Meghana Foods", NameNorm: "meghana", RegionID: geotest.ID(t, g, "Koramangala"), SourceCount: 5},
		{ID: 2, Name: "Central Tiffin Room", NameNorm: "central tiffin room", RegionID: blr, Aliases: []string{"CTR"}},
		{ID: 3, Name: "Paradise Biryani", NameNorm: "paradise biryani", RegionID: wf, Aliases: []string{"Paradise"}, SourceCount: 50},
		{ID: 4, Name: "Paradise", NameNorm: "paradise", RegionID: blr, SourceCount: 2},
		{ID: 5, Name: "Indiranagar Social", NameNorm: "indiranagar social", RegionID: blr, Aliases: []string{"Indiranagar"}},
		{ID: 6, Name: "Biryani House", NameNorm: "biryani house", RegionID: blr, Aliases: []string{"Biryani"}},
	})
	scan := func(text string, region int64) []Hit {
		t.Helper()
		res, err := Scan(context.Background(), nil, ix, g, ScanInput{Text: text, Tokens: pipeline.Tokenize(text), RegionID: region})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Trigram) != 0 {
			t.Fatalf("trigram pass ran without a database: %+v", res.Trigram)
		}
		return res.Merged
	}
	ids := func(hs []Hit) []int64 {
		var out []int64
		for _, h := range hs {
			out = append(out, h.RestaurantID)
		}
		return out
	}
	eq := func(a, b []int64) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	cases := []struct {
		name   string
		text   string
		region int64
		want   []int64
	}{
		{"name", "Went to Meghana Foods yesterday", 0, []int64{1}},
		{"possessive short name", "meghana's biryani is overrated", 0, []int64{1}},
		{"accents and case", "MEGHANA FOODS!!", 0, []int64{1}},
		{"upper-case acronym", "Breakfast at CTR, then Meghana", blr, []int64{1, 2}},
		{"lower-case acronym is a word, not a name", "the ctr of that ad was low", blr, nil},
		// Every Bengaluru locality is compatible with the city, so sources decide.
		{"same name, more sources wins", "Paradise is overrated", blr, []int64{3}},
		{"same name, unknown region", "Paradise is overrated", 0, []int64{3}},
		{"place-only alias never matches", "Indiranagar has good pubs", blr, nil},
		{"full name with a place word", "Drinks at Indiranagar Social", blr, []int64{5}},
		{"food-only alias never matches", "best biryani in town", blr, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ids(scan(c.text, c.region)); !eq(got, c.want) {
				t.Fatalf("Scan(%q) = %v, want %v", c.text, got, c.want)
			}
		})
	}

	hs := scan("Meghana Foods in Kormangala: boneless biryani and chicken 65. Meghana again!", blr)
	if len(hs) != 1 {
		t.Fatalf("hits = %+v", hs)
	}
	h := hs[0]
	if h.Method != MethodAlias || h.Similarity != 1 || h.Count != 2 || h.Matched != "Meghana Foods" ||
		h.Start != 0 || h.End != len("Meghana Foods") {
		t.Errorf("hit = %+v", h)
	}
	if len(h.Dishes) != 2 || h.Dishes[0] != "biryani" || h.Dishes[1] != "chicken 65" {
		t.Errorf("dishes = %q", h.Dishes)
	}
	if h.Evidence == "" {
		t.Error("evidence snippet missing")
	}
}
