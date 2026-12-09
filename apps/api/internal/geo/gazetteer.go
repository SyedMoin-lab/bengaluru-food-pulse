// Package geo resolves an item's region from, strongest first: the
// platform's own location, the target's region (subreddit or channel city),
// region names and aliases in the text, Indian PIN codes in the text, and
// (phase 3) an LLM guess. It never creates regions: every result is an
// existing regions row loaded into an in-memory gazetteer.
package geo

import (
	"context"
	"sort"
	"strings"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/pipeline"
)

// Region levels, coarse to fine.
const (
	LevelCountry  = "country"
	LevelState    = "state"
	LevelDistrict = "district"
	LevelCity     = "city"
	LevelLocality = "locality"
)

var levelRank = map[string]int{LevelCountry: 0, LevelState: 1, LevelDistrict: 2, LevelCity: 3, LevelLocality: 4}

// Region is one node of the region tree.
type Region struct {
	ID       int64
	ParentID int64 // 0 for a root
	Level    string
	Name     string
	Depth    int // root = 0
	Pincodes []string
	Aliases  []string
}

// Gazetteer is an immutable in-memory copy of regions, names, aliases and
// pincode prefixes. It is safe for concurrent use.
type Gazetteer struct {
	regions map[int64]*Region
	names   *pipeline.PhraseIndex[int64]
	pins    map[string][]int64 // pincode prefix -> regions
	maxPin  int
	// placeWords are the folded words of every name and alias, so restaurant
	// matching can ignore phrases that are only place names.
	placeWords map[string]bool
}

// New builds a gazetteer from region rows (db.ListRegions).
func New(rows []*model.Region) *Gazetteer {
	g := &Gazetteer{
		regions:    make(map[int64]*Region, len(rows)),
		names:      pipeline.NewPhraseIndex[int64](),
		pins:       map[string][]int64{},
		placeWords: map[string]bool{},
	}
	for _, r := range rows {
		reg := &Region{ID: r.ID, Level: r.Level, Name: r.Name, Pincodes: r.PincodePrefixes, Aliases: r.Aliases}
		if r.ParentID != nil {
			reg.ParentID = *r.ParentID
		}
		g.regions[r.ID] = reg
	}
	for _, r := range g.regions {
		r.Depth = g.depth(r.ID)
		for _, n := range append([]string{r.Name}, r.Aliases...) {
			for _, w := range g.names.Add(n, r.ID) {
				g.placeWords[w] = true
			}
		}
		for _, p := range r.Pincodes {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			g.pins[p] = append(g.pins[p], r.ID)
			g.maxPin = max(g.maxPin, len(p))
		}
	}
	return g
}

// Load reads the gazetteer from the database.
func Load(ctx context.Context, q db.DBTX) (*Gazetteer, error) {
	rows, err := db.ListRegions(ctx, q)
	if err != nil {
		return nil, err
	}
	return New(rows), nil
}

func (g *Gazetteer) depth(id int64) int {
	d := 0
	for seen := 0; seen < 64; seen++ {
		r, ok := g.regions[id]
		if !ok || r.ParentID == 0 {
			return d
		}
		id = r.ParentID
		d++
	}
	return d
}

// Region returns a region by id.
func (g *Gazetteer) Region(id int64) (*Region, bool) {
	r, ok := g.regions[id]
	return r, ok
}

// Len is the number of regions.
func (g *Gazetteer) Len() int { return len(g.regions) }

// IsAncestorOrSelf reports whether anc is id or one of its ancestors.
func (g *Gazetteer) IsAncestorOrSelf(anc, id int64) bool {
	for i := 0; i < 64 && id != 0; i++ {
		if id == anc {
			return true
		}
		r, ok := g.regions[id]
		if !ok {
			return false
		}
		id = r.ParentID
	}
	return false
}

// Related reports whether a and b are on one root-to-leaf path.
func (g *Gazetteer) Related(a, b int64) bool {
	return g.IsAncestorOrSelf(a, b) || g.IsAncestorOrSelf(b, a)
}

// LCA returns the lowest common ancestor of a and b (0 if none).
func (g *Gazetteer) LCA(a, b int64) int64 {
	anc := map[int64]bool{}
	for i := 0; i < 64 && a != 0; i++ {
		anc[a] = true
		r, ok := g.regions[a]
		if !ok {
			break
		}
		a = r.ParentID
	}
	for i := 0; i < 64 && b != 0; i++ {
		if anc[b] {
			return b
		}
		r, ok := g.regions[b]
		if !ok {
			break
		}
		b = r.ParentID
	}
	return 0
}

// CityOf returns the city-level ancestor-or-self of id (0 if id is above
// city level or unknown).
func (g *Gazetteer) CityOf(id int64) int64 {
	for i := 0; i < 64 && id != 0; i++ {
		r, ok := g.regions[id]
		if !ok {
			return 0
		}
		if levelRank[r.Level] < levelRank[LevelCity] {
			return 0
		}
		if r.Level == LevelCity {
			return id
		}
		id = r.ParentID
	}
	return 0
}

// Rank returns the level rank (country 0 ... locality 4) of a region.
func (g *Gazetteer) Rank(id int64) int {
	if r, ok := g.regions[id]; ok {
		return levelRank[r.Level]
	}
	return -1
}

// Lookup returns the regions whose name or alias folds to name exactly.
func (g *Gazetteer) Lookup(name string) []int64 {
	ids := append([]int64(nil), g.names.Lookup(name)...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// IsPlaceWord reports whether a folded word belongs to a region name or alias.
func (g *Gazetteer) IsPlaceWord(w string) bool { return g.placeWords[w] }

// Hit is a region name or alias found in text.
type Hit struct {
	RegionIDs  []int64 // more than one when the name is ambiguous
	Start, End int     // byte span in the text
	First      int     // token index of the first word
	Last       int     // token index after the last word
	Text       string  // folded matched words
}

// Match finds region names and aliases in text on word boundaries, case- and
// accent-insensitively, longest match first ("Koramangala 5th Block" wins
// over "Koramangala").
func (g *Gazetteer) Match(text string) []Hit { return g.MatchTokens(pipeline.Tokenize(text)) }

// MatchTokens is Match on pre-tokenized text.
func (g *Gazetteer) MatchTokens(toks []pipeline.Token) []Hit {
	ms := g.names.FindAll(toks)
	out := make([]Hit, 0, len(ms))
	for _, m := range ms {
		ids := dedupIDs(m.Values)
		out = append(out, Hit{RegionIDs: ids, Start: m.Start, End: m.End, First: m.First, Last: m.Last, Text: m.Key})
	}
	return out
}

func dedupIDs(ids []int64) []int64 {
	seen := map[int64]bool{}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
