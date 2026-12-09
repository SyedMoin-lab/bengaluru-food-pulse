package match

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/geo"
	"bengaluru-food-pulse/api/internal/pipeline"
)

// ScanInput is the text to scan for known restaurants.
type ScanInput struct {
	Text     string           // title + "\n" + body_text (pipeline.Output.ScanText)
	Tokens   []pipeline.Token // pipeline.Tokenize(Text)
	RegionID int64            // the item's region (0 = unknown), for disambiguation
	// MinSimilarity is the pg_trgm similarity floor for fuzzy hits
	// (cfg.Confidence.MinTrigramSimilarity).
	MinSimilarity float64
	// MaxPhrases caps the fuzzy candidate phrases sent to Postgres (default 300).
	MaxPhrases int
}

// Hit is one restaurant found in an item.
type Hit struct {
	RestaurantID int64    `json:"restaurant_id"`
	Name         string   `json:"name"`
	RegionID     int64    `json:"region_id,omitempty"`
	Method       string   `json:"method"`     // alias | trigram
	Similarity   float64  `json:"similarity"` // 1 for alias hits
	Agreement    bool     `json:"agreement"`  // alias and trigram both found it (different spans)
	Matched      string   `json:"matched"`    // the text as written
	Phrase       string   `json:"phrase"`     // folded words that matched
	Start        int      `json:"start"`      // byte offsets in ScanInput.Text
	End          int      `json:"end"`
	Evidence     string   `json:"evidence"` // surrounding snippet
	Dishes       []string `json:"dishes"`   // lexicon dishes within dishWindow words
	Count        int      `json:"count"`    // spans found for this restaurant and method
}

// ScanResult holds the hits per method and merged per restaurant.
type ScanResult struct {
	Alias   []Hit `json:"alias"`
	Trigram []Hit `json:"trigram"`
	Merged  []Hit `json:"merged"` // one per restaurant, sorted by restaurant id
}

// dishWindow is how many words around a restaurant hit count as "near" for
// attaching dishes.
const dishWindow = 12

// Scan finds approved restaurants in text.
//
// Method alias: exact name, normalized name or alias, on word boundaries,
// case/accent-insensitive, longest match first, from the in-memory index.
//
// Method trigram: candidate phrases (1-4 words not covered by an alias or
// place-name hit, not starting or ending with a stop word, not made only of
// stop/food/generic words, normalized like names) are matched in one query
// with the pg_trgm % operator against restaurants.name_norm (GIN index;
// pg_trgm.similarity_threshold is set for the transaction) and kept when
// similarity >= MinSimilarity and the word counts differ by at most one.
//
// Only approved restaurants are scanned: candidates are unvetted LLM names,
// and an exact hit on a junk candidate name would otherwise approve it.
// With a nil q only the alias pass runs. q should be a transaction: the
// threshold GUC is transaction-local (outside one, the % prefilter uses the
// pg_trgm default of 0.3; results are still filtered by MinSimilarity).
func Scan(ctx context.Context, q db.DBTX, ix *Index, g *geo.Gazetteer, in ScanInput) (ScanResult, error) {
	var res ScanResult
	toks := in.Tokens
	if toks == nil {
		toks = pipeline.Tokenize(in.Text)
	}
	if len(toks) == 0 || ix == nil {
		return res, nil
	}
	covered := make([]bool, len(toks))

	// ---- alias
	type agg struct {
		hit   Hit
		first int
		last  int
	}
	alias := map[int64]*agg{}
	matches := ix.phrases.FindAllFunc(toks, func(m pipeline.PhraseMatch[aliasRef]) bool {
		if g != nil {
			place := true
			for _, t := range toks[m.First:m.Last] {
				if !g.IsPlaceWord(t.Text) {
					place = false
					break
				}
			}
			if place {
				return false
			}
		}
		for _, v := range m.Values {
			if !v.Acronym || isUpper(in.Text[m.Start:m.End]) {
				return true
			}
		}
		return false
	})
	for _, m := range matches {
		var ids []int64
		for _, v := range m.Values {
			if !v.Acronym || isUpper(in.Text[m.Start:m.End]) {
				ids = append(ids, v.ID)
			}
		}
		id := ix.choose(ids, g, in.RegionID)
		for k := m.First; k < m.Last; k++ {
			covered[k] = true
		}
		if a, ok := alias[id]; ok {
			a.hit.Count++
			continue
		}
		r := ix.byID[id]
		alias[id] = &agg{first: m.First, last: m.Last, hit: Hit{
			RestaurantID: id, Name: r.Name, RegionID: r.RegionID, Method: MethodAlias, Similarity: 1,
			Matched: in.Text[m.Start:m.End], Phrase: m.Key, Start: m.Start, End: m.End, Count: 1,
		}}
	}

	// ---- trigram
	if g != nil {
		for _, h := range g.MatchTokens(toks) {
			for k := h.First; k < h.Last; k++ {
				covered[k] = true
			}
		}
	}
	phrases, spans := fuzzyPhrases(toks, covered, in.MaxPhrases)
	trig := map[int64]*agg{}
	if len(phrases) > 0 && ix.Len() > 0 && q != nil {
		rows, err := trigramCandidates(ctx, q, phrases, in.MinSimilarity)
		if err != nil {
			return res, err
		}
		// One restaurant per phrase: best similarity, then region
		// compatibility (same name in several cities), then lowest id.
		bestByOrd := map[int]trigramRow{}
		for _, r := range rows {
			pw := len(strings.Fields(phrases[r.ord]))
			nw := len(strings.Fields(r.nameNorm))
			if pw-nw > 1 || nw-pw > 1 {
				continue
			}
			cur, ok := bestByOrd[r.ord]
			if !ok || r.sim > cur.sim ||
				(r.sim == cur.sim && better(regionCompat(g, in.RegionID, r.regionID), r.id, regionCompat(g, in.RegionID, cur.regionID), cur.id)) {
				bestByOrd[r.ord] = r
			}
		}
		ords := make([]int, 0, len(bestByOrd))
		for o := range bestByOrd {
			ords = append(ords, o)
		}
		sort.Ints(ords)
		for _, o := range ords {
			best := bestByOrd[o]
			sp := spans[best.ord]
			if a, ok := trig[best.id]; ok {
				if best.sim > a.hit.Similarity || (best.sim == a.hit.Similarity && sp[0] < a.first) {
					a.hit.Similarity, a.first, a.last = best.sim, sp[0], sp[1]
					a.hit.Start, a.hit.End = toks[sp[0]].Start, toks[sp[1]-1].End
					a.hit.Phrase, a.hit.Matched = phrases[best.ord], in.Text[a.hit.Start:a.hit.End]
				}
				a.hit.Count++
				continue
			}
			start, end := toks[sp[0]].Start, toks[sp[1]-1].End
			trig[best.id] = &agg{first: sp[0], last: sp[1], hit: Hit{
				RestaurantID: best.id, Name: best.name, RegionID: best.regionID, Method: MethodTrigram,
				Similarity: round4(best.sim), Matched: in.Text[start:end], Phrase: phrases[best.ord],
				Start: start, End: end, Count: 1,
			}}
		}
	}

	// ---- dishes, evidence, merge
	food := ScoreFood(toks)
	finish := func(a *agg) Hit {
		h := a.hit
		h.Evidence = snippet(in.Text, h.Start, h.End)
		h.Dishes = nearDishes(food.Dishes, a.first, a.last)
		return h
	}
	merged := map[int64]Hit{}
	for _, id := range sortedKeys(alias) {
		h := finish(alias[id])
		res.Alias = append(res.Alias, h)
		merged[id] = h
	}
	for _, id := range sortedKeys(trig) {
		h := finish(trig[id])
		res.Trigram = append(res.Trigram, h)
		if m, ok := merged[id]; ok {
			m.Agreement = true
			m.Dishes = unionSorted(m.Dishes, h.Dishes)
			merged[id] = m
			continue
		}
		merged[id] = h
	}
	for _, id := range sortedKeys(merged) {
		res.Merged = append(res.Merged, merged[id])
	}
	return res, nil
}

func better(compatA int, idA int64, compatB int, idB int64) bool {
	if compatA != compatB {
		return compatA > compatB
	}
	return idA < idB
}

// choose picks one restaurant among several sharing a matched name:
// region-compatible first, then most sources, then lowest id.
func (ix *Index) choose(ids []int64, g *geo.Gazetteer, region int64) int64 {
	best := ids[0]
	for _, id := range ids[1:] {
		a, b := ix.byID[id], ix.byID[best]
		ca, cb := regionCompat(g, region, a.RegionID), regionCompat(g, region, b.RegionID)
		switch {
		case ca != cb:
			if ca > cb {
				best = id
			}
		case a.SourceCount != b.SourceCount:
			if a.SourceCount > b.SourceCount {
				best = id
			}
		case id < best:
			best = id
		}
	}
	return best
}

func isUpper(s string) bool {
	has := false
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			has = true
		}
	}
	return has
}

// fuzzyPhrases builds the candidate phrases for trigram matching and their
// token spans [first, last).
func fuzzyPhrases(toks []pipeline.Token, covered []bool, maxPhrases int) ([]string, [][2]int) {
	if maxPhrases <= 0 {
		maxPhrases = 300
	}
	seen := map[string]bool{}
	var phrases []string
	var spans [][2]int
	for n := 1; n <= 4; n++ {
		for i := 0; i+n <= len(toks); i++ {
			ok := true
			noise := true
			words := make([]string, 0, n)
			for k := i; k < i+n; k++ {
				if covered[k] {
					ok = false
					break
				}
				w := toks[k].Text
				if !isNoiseWord(w) {
					noise = false
				}
				words = append(words, w)
			}
			if !ok || noise || stopWords[words[0]] || stopWords[words[n-1]] {
				continue
			}
			phrase := NormalizeName(strings.Join(words, " "))
			if utf8.RuneCountInString(phrase) < 4 || seen[phrase] || allDigits(strings.ReplaceAll(phrase, " ", "")) {
				continue
			}
			seen[phrase] = true
			phrases = append(phrases, phrase)
			spans = append(spans, [2]int{i, i + n})
			if len(phrases) >= maxPhrases {
				return phrases, spans
			}
		}
	}
	return phrases, spans
}

type trigramRow struct {
	ord      int // index into phrases
	id       int64
	name     string
	nameNorm string
	regionID int64
	sim      float64
}

func trigramCandidates(ctx context.Context, q db.DBTX, phrases []string, minSim float64) ([]trigramRow, error) {
	if _, err := q.Exec(ctx, `SELECT set_config('pg_trgm.similarity_threshold', $1, true)`,
		strconv.FormatFloat(minSim, 'f', -1, 64)); err != nil {
		return nil, fmt.Errorf("set similarity threshold: %w", err)
	}
	rows, err := q.Query(ctx, `
		SELECT (p.ord - 1)::int, r.id, r.name, r.name_norm, COALESCE(r.region_id, 0),
		       similarity(p.phrase, r.name_norm)::float8
		FROM unnest($1::text[]) WITH ORDINALITY AS p(phrase, ord)
		JOIN restaurants r ON r.name_norm % p.phrase
		WHERE r.status = 'approved' AND r.merged_into IS NULL
		  AND similarity(p.phrase, r.name_norm) >= $2
		ORDER BY 1, 6 DESC, 2`, phrases, minSim)
	if err != nil {
		return nil, fmt.Errorf("trigram scan: %w", err)
	}
	defer rows.Close()
	var out []trigramRow
	for rows.Next() {
		var r trigramRow
		if err := rows.Scan(&r.ord, &r.id, &r.name, &r.nameNorm, &r.regionID, &r.sim); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func nearDishes(dishes []DishHit, first, last int) []string {
	var out []string
	for _, d := range dishes {
		if d.Last >= first-dishWindow && d.First <= last+dishWindow {
			out = append(out, d.Dish)
		}
	}
	return unionSorted(out)
}

func unionSorted(lists ...[]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, l := range lists {
		for _, s := range l {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// snippetRadius is how many bytes of context an evidence span keeps on
// each side of the match.
const snippetRadius = 80

// snippet returns text around [start, end) on rune and word boundaries,
// on one line, with "…" where it was cut.
func snippet(text string, start, end int) string {
	a, b := max(0, start-snippetRadius), min(len(text), end+snippetRadius)
	for a > 0 && !utf8.RuneStart(text[a]) {
		a--
	}
	for b < len(text) && !utf8.RuneStart(text[b]) {
		b++
	}
	if a > 0 {
		if i := strings.IndexAny(text[a:start], " \n"); i >= 0 {
			a += i + 1
		}
	}
	if b < len(text) {
		if i := strings.LastIndexAny(text[end:b], " \n"); i >= 0 {
			b = end + i
		}
	}
	s := strings.Join(strings.Fields(text[a:b]), " ")
	if a > 0 {
		s = "…" + s
	}
	if b < len(text) {
		s += "…"
	}
	return s
}

func sortedKeys[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
