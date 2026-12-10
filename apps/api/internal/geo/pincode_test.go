package geo_test

import (
	"slices"
	"testing"

	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/geo/geotest"
)

func TestFindPincodes(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"Meghana Foods, Koramangala, Bengaluru 560034", []string{"560034"}},
		{"Bangalore - 560 034", []string{"560034"}},
		{"pins 560034, 600017 and 560034 again", []string{"560034", "600017"}},
		{"(560102)", []string{"560102"}},
		{"cost 500000 rupees", nil},
		{"Rs 560034 for the wedding", nil},
		{"Rs.560034", nil},
		{"₹ 500034", nil},
		{"INR600017", nil},
		{"call 9876543210", nil},
		{"order id 05600341", nil},
		{"1.560034 km", nil},
		{"560034.5", nil},
		{"0560034", nil},
		{"room 56003", nil},
	}
	for _, c := range cases {
		if got := geo.FindPincodes(c.text); !slices.Equal(got, c.want) {
			t.Errorf("FindPincodes(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestResolvePincode(t *testing.T) {
	g := geotest.Seeded(t)
	cases := []struct {
		pin     string
		want    string
		wantLen int
	}{
		{"560034", "Koramangala", 6},
		{"560095", "Koramangala", 6},
		{"560102", "HSR Layout", 6},
		{"560001", "Bengaluru", 3},
		{"571401", "Karnataka", 2},
		{"500032", "Gachibowli", 6},
		{"500081", "Hyderabad", 3},
		{"600017", "T Nagar", 6},
		{"641001", "Tamil Nadu", 2},
		{"110001", "", 0},
	}
	for _, c := range cases {
		id, n, ok := g.ResolvePincode(c.pin)
		if c.want == "" {
			if ok {
				t.Errorf("ResolvePincode(%s) = %d, want none", c.pin, id)
			}
			continue
		}
		if !ok || id != geotest.ID(t, g, c.want) || n != c.wantLen {
			r, _ := g.Region(id)
			t.Errorf("ResolvePincode(%s) = %v (prefix %d, ok %v), want %s (prefix %d)", c.pin, r, n, ok, c.want, c.wantLen)
		}
	}
}
