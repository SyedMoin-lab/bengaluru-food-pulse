// Package geotest builds a gazetteer from the embedded seed file without a
// database, for unit tests in geo, match and jobs.
package geotest

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"bengaluru-food-pulse/api/internal/geo"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/seeds"
)

type node struct {
	Name            string   `yaml:"name"`
	Level           string   `yaml:"level"`
	PincodePrefixes []string `yaml:"pincode_prefixes"`
	Aliases         []string `yaml:"aliases"`
	Children        []node   `yaml:"children"`
}

// Seeded returns a gazetteer of seeds/regions.yaml with ids assigned in
// file order (1 = India).
func Seeded(tb testing.TB) *geo.Gazetteer {
	tb.Helper()
	var roots []node
	if err := yaml.Unmarshal(seeds.Regions, &roots); err != nil {
		tb.Fatalf("parse regions.yaml: %v", err)
	}
	var rows []*model.Region
	var next int64
	var walk func(n node, parent *int64)
	walk = func(n node, parent *int64) {
		next++
		id := next
		rows = append(rows, &model.Region{ID: id, Level: n.Level, ParentID: parent, Name: n.Name,
			PincodePrefixes: n.PincodePrefixes, Aliases: n.Aliases})
		for _, c := range n.Children {
			walk(c, &id)
		}
	}
	for _, r := range roots {
		walk(r, nil)
	}
	return geo.New(rows)
}

// ID returns the id of the region named name (exact, case-insensitive).
func ID(tb testing.TB, g *geo.Gazetteer, name string) int64 {
	tb.Helper()
	for _, id := range g.Lookup(name) {
		if r, ok := g.Region(id); ok && strings.EqualFold(r.Name, name) {
			return id
		}
	}
	tb.Fatalf("region %q not in gazetteer", name)
	return 0
}
