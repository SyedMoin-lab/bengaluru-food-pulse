package geo

import (
	"math"
	"sort"
	"strings"

	"bengaluru-food-pulse/api/internal/pipeline"
)

// Region methods, strongest evidence first. A refined result joins methods
// with "+" ("target+gazetteer").
const (
	MethodPlatform  = "platform"
	MethodTarget    = "target"
	MethodGazetteer = "gazetteer"
	MethodPincode   = "pincode"
	MethodLLM       = "llm"
)

// Base strength of each method (region_strength, 0..1), before the level
// factor. They decrease with the evidence order, so "strongest evidence
// first" and "highest strength" agree.
var methodStrength = map[string]float64{
	MethodPlatform:  0.95,
	MethodTarget:    0.85,
	MethodGazetteer: 0.70,
	MethodPincode:   0.60,
	MethodLLM:       0.50,
}

// levelFactor scales strength by how specific the region is: "India" (r/india,
// or the word "India" in a post) says little about where a restaurant is.
var levelFactor = map[string]float64{
	LevelLocality: 1.0, LevelCity: 1.0, LevelDistrict: 0.8, LevelState: 0.55, LevelCountry: 0.3,
}

// ambiguousFactor scales evidence that had to pick between conflicting
// regions (hits in two cities, a majority vote).
const ambiguousFactor = 0.75

// maxStrength caps combined strength.
const maxStrength = 0.99

// Evidence is one source of region evidence.
type Evidence struct {
	Method   string  `json:"method"`
	RegionID int64   `json:"region_id"`
	Strength float64 `json:"strength"`
	Detail   string  `json:"detail,omitempty"`
	// Used: "chosen", "refined", "agrees" or "conflicts" (how Resolve used it).
	Used string `json:"used,omitempty"`
}

// Resolution is an item's region decision (items.region_id, region_method,
// region_strength).
type Resolution struct {
	RegionID int64      `json:"region_id"` // 0 = unknown
	Method   string     `json:"method"`
	Strength float64    `json:"strength"`
	Evidence []Evidence `json:"evidence,omitempty"`
}

// Input is what Resolve looks at.
type Input struct {
	PlatformLocation string
	TargetRegionIDs  []int64
	Text             string           // title + body text
	Tokens           []pipeline.Token // optional: Tokenize(Text)
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }

func noisyOr(a, b float64) float64 { return math.Min(maxStrength, 1-(1-a)*(1-b)) }

func (g *Gazetteer) strength(method string, id int64, ambiguous bool) float64 {
	s := methodStrength[method]
	if r, ok := g.regions[id]; ok {
		s *= levelFactor[r.Level]
	}
	if ambiguous {
		s *= ambiguousFactor
	}
	return round4(s)
}

// Resolve applies the evidence in order platform > target > gazetteer >
// pincode. The first method that yields a region is chosen. Weaker evidence
// can then only:
//
//   - refine it, when it points at a strict descendant (target Bengaluru +
//     "Kormangala" in the text = Koramangala): region becomes the
//     descendant, method "target+gazetteer", strength noisy-OR of both;
//   - agree, when it points at the same region or an ancestor at city level
//     or finer: strength becomes the noisy-OR, method gets "+method";
//   - conflict otherwise: ignored (never overrides a stronger method).
func (g *Gazetteer) Resolve(in Input) Resolution {
	var evs []Evidence
	if in.PlatformLocation != "" {
		if id, amb, ok := g.combineHits(g.Match(in.PlatformLocation), 0); ok {
			evs = append(evs, Evidence{Method: MethodPlatform, RegionID: id, Strength: g.strength(MethodPlatform, id, amb),
				Detail: in.PlatformLocation})
		}
	}
	if id, amb, ok := g.combineIDs(in.TargetRegionIDs); ok {
		evs = append(evs, Evidence{Method: MethodTarget, RegionID: id, Strength: g.strength(MethodTarget, id, amb)})
	}
	context := int64(0)
	if len(evs) > 0 {
		context = evs[0].RegionID
	}
	toks := in.Tokens
	if toks == nil {
		toks = pipeline.Tokenize(in.Text)
	}
	if hits := g.MatchTokens(toks); len(hits) > 0 {
		if id, amb, ok := g.combineHits(hits, context); ok {
			var words []string
			for _, h := range hits {
				words = append(words, h.Text)
			}
			evs = append(evs, Evidence{Method: MethodGazetteer, RegionID: id, Strength: g.strength(MethodGazetteer, id, amb),
				Detail: strings.Join(dedupStrings(words), ", ")})
		}
	}
	if pins := FindPincodes(in.Text); len(pins) > 0 {
		var ids []int64
		for _, p := range pins {
			if id, _, ok := g.ResolvePincode(p); ok {
				ids = append(ids, id)
			}
		}
		if id, amb, ok := g.combineIDs(ids); ok {
			evs = append(evs, Evidence{Method: MethodPincode, RegionID: id, Strength: g.strength(MethodPincode, id, amb),
				Detail: strings.Join(pins, ", ")})
		}
	}
	var res Resolution
	for _, e := range evs {
		res = g.Refine(res, e)
	}
	return res
}

// Refine folds one more (weaker) piece of evidence into res by the rules of
// Resolve. With an empty res the evidence is simply chosen. Phase 3 uses it
// (through ApplyLLMGuess) for LLM guesses.
//
// A method already part of res.Method adds no strength a second time, so
// applying the same evidence again (a retried enrich job) is a no-op.
func (g *Gazetteer) Refine(res Resolution, e Evidence) Resolution {
	if _, ok := g.regions[e.RegionID]; !ok {
		return res
	}
	counted := hasMethod(res.Method, e.Method)
	switch {
	case res.RegionID == 0:
		e.Used = "chosen"
		res.RegionID, res.Method, res.Strength = e.RegionID, e.Method, e.Strength
	case e.RegionID != res.RegionID && g.IsAncestorOrSelf(res.RegionID, e.RegionID):
		e.Used = "refined"
		res.RegionID = e.RegionID
		res.Method = joinMethod(res.Method, e.Method)
		if !counted {
			res.Strength = round4(noisyOr(res.Strength, e.Strength))
		}
	case g.IsAncestorOrSelf(e.RegionID, res.RegionID) && g.Rank(e.RegionID) >= levelRank[LevelCity]:
		e.Used = "agrees"
		res.Method = joinMethod(res.Method, e.Method)
		if !counted {
			res.Strength = round4(noisyOr(res.Strength, e.Strength))
		}
	default:
		e.Used = "conflicts"
	}
	res.Evidence = append(res.Evidence, e)
	return res
}

func hasMethod(methods, m string) bool {
	for _, x := range strings.Split(methods, "+") {
		if x == m {
			return true
		}
	}
	return false
}

func joinMethod(a, b string) string {
	if hasMethod(a, b) {
		return a
	}
	if a == "" {
		return b
	}
	return a + "+" + b
}

// combineIDs merges several region ids into one:
//   - all on one root-to-leaf path: the deepest;
//   - diverging inside one city (two localities): their common ancestor;
//   - in different cities: the city with the most support (ambiguous), or,
//     on a tie, their common ancestor (ambiguous).
func (g *Gazetteer) combineIDs(ids []int64) (int64, bool, bool) {
	counts := map[int64]int{}
	for _, id := range ids {
		if _, ok := g.regions[id]; ok {
			counts[id]++
		}
	}
	return g.combineCounts(counts)
}

func (g *Gazetteer) combineCounts(counts map[int64]int) (int64, bool, bool) {
	if len(counts) == 0 {
		return 0, false, false
	}
	ids := make([]int64, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	lca := ids[0]
	for _, id := range ids[1:] {
		lca = g.LCA(lca, id)
	}
	deepest := ids[0]
	for _, id := range ids[1:] {
		if g.regions[id].Depth > g.regions[deepest].Depth {
			deepest = id
		}
	}
	chain := true
	for _, id := range ids {
		if !g.IsAncestorOrSelf(id, deepest) {
			chain = false
			break
		}
	}
	if chain {
		return deepest, false, true
	}
	if lca != 0 && g.Rank(lca) >= levelRank[LevelCity] {
		return lca, false, true
	}
	// Different cities (or regions above city level): vote by city.
	support := map[int64]int{}
	for id, n := range counts {
		key := g.CityOf(id)
		if key == 0 {
			key = id
		}
		support[key] += n
	}
	best, bestN, tie := int64(0), -1, false
	keys := make([]int64, 0, len(support))
	for k := range support {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		switch n := support[k]; {
		case n > bestN:
			best, bestN, tie = k, n, false
		case n == bestN:
			tie = true
		}
	}
	if tie || best == 0 {
		if lca == 0 {
			return 0, false, false
		}
		return lca, true, true
	}
	if g.CityOf(best) != best {
		return best, true, true // the winner is a state or country mention
	}
	// Within the winning city, keep the most specific consistent region.
	inside := map[int64]int{}
	for id, n := range counts {
		if g.IsAncestorOrSelf(best, id) {
			inside[id] = n
		}
	}
	if id, _, ok := g.combineCounts(inside); ok && g.IsAncestorOrSelf(best, id) {
		return id, true, true
	}
	return best, true, true
}

// combineHits resolves ambiguous names (one word, several regions) against
// the context region and the unambiguous hits, then combines.
func (g *Gazetteer) combineHits(hits []Hit, context int64) (int64, bool, bool) {
	counts := map[int64]int{}
	var ambiguous [][]int64
	for _, h := range hits {
		if len(h.RegionIDs) == 1 {
			counts[h.RegionIDs[0]]++
		} else if len(h.RegionIDs) > 1 {
			ambiguous = append(ambiguous, h.RegionIDs)
		}
	}
	for _, ids := range ambiguous {
		var pick []int64
		for _, id := range ids {
			if context != 0 && g.Related(context, id) {
				pick = append(pick, id)
				continue
			}
			for known := range counts {
				if g.Related(known, id) {
					pick = append(pick, id)
					break
				}
			}
		}
		if len(pick) == 1 {
			counts[pick[0]]++
		}
	}
	return g.combineCounts(counts)
}

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
