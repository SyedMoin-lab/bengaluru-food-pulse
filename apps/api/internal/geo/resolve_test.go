package geo_test

import (
	"testing"

	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/geo/geotest"
)

func TestResolve(t *testing.T) {
	g := geotest.Seeded(t)
	id := func(n string) int64 { return geotest.ID(t, g, n) }
	cases := []struct {
		name     string
		in       geo.Input
		region   string // "" = unknown
		method   string
		strength float64
	}{
		{
			name: "target city refined by locality alias",
			in:   geo.Input{TargetRegionIDs: []int64{id("Bengaluru")}, Text: "Best biryani in Kormangala?"},
			// noisy-OR(0.85 target, 0.70 gazetteer) = 1 - 0.15*0.30
			region: "Koramangala", method: "target+gazetteer", strength: 0.955,
		},
		{
			name:   "conflicting city in text never overrides the target",
			in:     geo.Input{TargetRegionIDs: []int64{id("Bengaluru")}, Text: "Visiting Hyderabad next week, where to eat?"},
			region: "Bengaluru", method: "target", strength: 0.85,
		},
		{
			name: "country target (r/india) refined by city name",
			in:   geo.Input{TargetRegionIDs: []int64{id("India")}, Text: "Bangalore people, what is the best dosa?"},
			// target at country level is 0.85*0.3 = 0.255; noisy-OR with 0.70
			region: "Bengaluru", method: "target+gazetteer", strength: 0.7765,
		},
		{
			name:   "platform location wins over a conflicting target",
			in:     geo.Input{PlatformLocation: "Koramangala, Bengaluru", TargetRegionIDs: []int64{id("Hyderabad")}, Text: "great food"},
			region: "Koramangala", method: "platform", strength: 0.95,
		},
		{
			name:   "two localities of one city give the city",
			in:     geo.Input{Text: "Indiranagar or Koramangala for brunch?"},
			region: "Bengaluru", method: "gazetteer", strength: 0.70,
		},
		{
			name: "majority city wins, then its locality (ambiguous)",
			in:   geo.Input{Text: "Hyderabad biryani vs Bangalore biryani: Bangalore wins, Meghana in Koramangala"},
			// 0.70 * 0.75 ambiguity
			region: "Koramangala", method: "gazetteer", strength: 0.525,
		},
		{
			name: "tie between cities gives their common ancestor",
			in:   geo.Input{Text: "Hyderabad or Chennai for a food trip?"},
			// 0.70 * 0.3 country * 0.75 ambiguity
			region: "India", method: "gazetteer", strength: 0.1575,
		},
		{
			name:   "pincode only",
			in:     geo.Input{Text: "Address: 80 Feet Road, 560034"},
			region: "Koramangala", method: "pincode", strength: 0.60,
		},
		{
			name: "pincode refines target",
			in:   geo.Input{TargetRegionIDs: []int64{id("Bengaluru")}, Text: "new place, pin 560038"},
			// 1 - 0.15*0.40
			region: "Indiranagar", method: "target+pincode", strength: 0.94,
		},
		{
			name: "city pincode agrees with locality",
			in:   geo.Input{Text: "Koramangala outlet, Bengaluru 560001"},
			// gazetteer Koramangala (Bengaluru hit is its ancestor: chain), pincode 560 -> Bengaluru agrees
			region: "Koramangala", method: "gazetteer+pincode", strength: 0.88,
		},
		{
			name:   "money is not a pincode",
			in:     geo.Input{Text: "spent 500000 rupees on the wedding food"},
			region: "",
		},
		{
			name:   "nothing at all",
			in:     geo.Input{Text: "what should I cook tonight"},
			region: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := g.Resolve(c.in)
			if c.region == "" {
				if res.RegionID != 0 {
					r, _ := g.Region(res.RegionID)
					t.Fatalf("got region %v, want none", r.Name)
				}
				return
			}
			r, _ := g.Region(res.RegionID)
			if res.RegionID != id(c.region) || res.Method != c.method || res.Strength != c.strength {
				name := ""
				if r != nil {
					name = r.Name
				}
				t.Fatalf("got %s/%s/%v, want %s/%s/%v (evidence %+v)", name, res.Method, res.Strength,
					c.region, c.method, c.strength, res.Evidence)
			}
			if res.Strength < 0 || res.Strength > 1 {
				t.Fatalf("strength %v outside 0..1", res.Strength)
			}
		})
	}
}

func TestResolveRecordsConflicts(t *testing.T) {
	g := geotest.Seeded(t)
	res := g.Resolve(geo.Input{TargetRegionIDs: []int64{geotest.ID(t, g, "Chennai")}, Text: "Banjara Hills cafe"})
	if len(res.Evidence) != 2 || res.Evidence[0].Used != "chosen" || res.Evidence[1].Used != "conflicts" {
		t.Fatalf("evidence = %+v", res.Evidence)
	}
}

func TestResolveGuessAndRefineAreIdempotent(t *testing.T) {
	g := geotest.Seeded(t)
	blr := geotest.ID(t, g, "Bengaluru")
	base := g.Resolve(geo.Input{TargetRegionIDs: []int64{blr}, Text: "where to eat"})

	ev, ok := g.ResolveGuess("Koramangala, Bangalore", blr)
	if !ok || ev.RegionID != geotest.ID(t, g, "Koramangala") || ev.Method != geo.MethodLLM {
		t.Fatalf("guess = %+v, %v", ev, ok)
	}
	once := g.Refine(base, ev)
	twice := g.Refine(once, ev)
	if once.RegionID != twice.RegionID || once.Method != twice.Method || once.Strength != twice.Strength {
		t.Fatalf("refining twice changed the result: %+v -> %+v", once, twice)
	}
	if once.Method != "target+llm" || once.Strength != 0.925 {
		t.Fatalf("refined = %s/%v", once.Method, once.Strength)
	}

	if _, ok := g.ResolveGuess("Mumbai", 0); ok {
		t.Error("a region not in the gazetteer resolved")
	}
	if ev, ok := g.ResolveGuess("somewhere with pin 600020", 0); !ok || ev.RegionID != geotest.ID(t, g, "Adyar") {
		t.Errorf("pincode guess = %+v, %v", ev, ok)
	}
	// A conflicting guess is recorded but changes nothing.
	hyd, _ := g.ResolveGuess("Hyderabad", 0)
	if got := g.Refine(once, hyd); got.RegionID != once.RegionID || got.Strength != once.Strength {
		t.Errorf("conflicting guess changed the region: %+v", got)
	}
}
