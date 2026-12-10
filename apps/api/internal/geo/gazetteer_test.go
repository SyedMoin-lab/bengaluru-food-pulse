package geo_test

import (
	"strings"
	"testing"

	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/geo/geotest"
)

func hitNames(t *testing.T, g *geo.Gazetteer, text string) string {
	t.Helper()
	var out []string
	for _, h := range g.Match(text) {
		var names []string
		for _, id := range h.RegionIDs {
			r, _ := g.Region(id)
			names = append(names, r.Name)
		}
		out = append(out, strings.Join(names, "|"))
	}
	return strings.Join(out, ", ")
}

func TestGazetteerAliasMatching(t *testing.T) {
	g := geotest.Seeded(t)
	cases := []struct{ text, want string }{
		{"Best biryani in Bangalore?", "Bengaluru"},
		{"best biryani in bengaluru", "Bengaluru"},
		{"BENGALURU's best dosa", "Bengaluru"},
		{"BLR food scene", "Bengaluru"},
		{"Kormangala or Koramangala?", "Koramangala, Koramangala"},
		{"cafes in Koramangala 5th Block", "Koramangala"},
		{"HSR Layout and HSR", "HSR Layout, HSR Layout"},
		{"Hyd biryani vs Madras filter coffee", "Hyderabad, Chennai"},
		{"shopping in T. Nagar", "T Nagar"},
		{"Indiranagar, Whitefield; Jayanagar", "Indiranagar, Whitefield, Jayanagar"},
		{"Banjara Hills to Jubilee Hills", "Banjara Hills, Jubilee Hills"},
		{"Karnataka style meals, Tamil Nadu and Telangana too", "Karnataka, Tamil Nadu, Telangana"},
		{"Indian food in India", "India"},
		{"I am a Bangalorean, not from Hyderabadi family", ""},
		{"koramangalaa typo and blrr", ""},
	}
	for _, c := range cases {
		if got := hitNames(t, g, c.text); got != c.want {
			t.Errorf("Match(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestGazetteerHitOffsets(t *testing.T) {
	g := geotest.Seeded(t)
	text := "Café near Koramangala 5th Block, Bengaluru"
	hits := g.Match(text)
	if len(hits) != 2 {
		t.Fatalf("hits = %+v", hits)
	}
	if got := text[hits[0].Start:hits[0].End]; got != "Koramangala 5th Block" {
		t.Errorf("first hit spans %q", got)
	}
	if got := text[hits[1].Start:hits[1].End]; got != "Bengaluru" {
		t.Errorf("second hit spans %q", got)
	}
}

func TestGazetteerTree(t *testing.T) {
	g := geotest.Seeded(t)
	id := func(n string) int64 { return geotest.ID(t, g, n) }
	if !g.IsAncestorOrSelf(id("Bengaluru"), id("Koramangala")) || g.IsAncestorOrSelf(id("Koramangala"), id("Bengaluru")) {
		t.Error("IsAncestorOrSelf wrong")
	}
	if g.LCA(id("Koramangala"), id("Indiranagar")) != id("Bengaluru") {
		t.Error("LCA of two Bengaluru localities is not Bengaluru")
	}
	if g.LCA(id("Koramangala"), id("Adyar")) != id("India") {
		t.Error("LCA across states is not India")
	}
	if g.CityOf(id("Koramangala")) != id("Bengaluru") || g.CityOf(id("Karnataka")) != 0 {
		t.Error("CityOf wrong")
	}
	if !g.Related(id("Chennai"), id("Velachery")) || g.Related(id("Chennai"), id("Hyderabad")) {
		t.Error("Related wrong")
	}
	if !g.IsPlaceWord("koramangala") || !g.IsPlaceWord("block") || g.IsPlaceWord("biryani") {
		t.Error("IsPlaceWord wrong")
	}
}
