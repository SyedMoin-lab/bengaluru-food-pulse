package match

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/geo"
	"bengaluru-food-pulse/api/internal/pipeline"
)

// Restaurant categories (restaurants.category).
var categories = map[string]bool{"restaurant": true, "cafe": true, "bakery": true}

// NeutralSimilarity is the similarity reported for a newly created
// candidate: it matched nothing known, so the similarity term of the
// confidence formula contributes nothing (w_similarity * (0.5 - 0.5) = 0).
const NeutralSimilarity = 0.5

// Resolver links an extracted restaurant name to a restaurants row.
type Resolver struct {
	Cfg config.Confidence
	Gaz *geo.Gazetteer // optional: region-aware ranking and place-suffix stripping
}

// ResolveInput is one extracted name.
type ResolveInput struct {
	Name     string // as extracted ("Meghana Foods", "Truffles, Koramangala")
	RegionID int64  // the item's region (0 = unknown)
	Category string // restaurant | cafe | bakery ("" = restaurant)
}

// Resolution is the resolver's answer.
type Resolution struct {
	Restaurant Restaurant `json:"restaurant"`
	// Similarity is word_similarity(normalized name, restaurants.name_norm)
	// for an existing match, NeutralSimilarity for a created candidate.
	Similarity float64 `json:"similarity"`
	Created    bool    `json:"created"`  // a new candidate row was inserted
	Rejected   bool    `json:"rejected"` // the matched restaurant was rejected by a reviewer
}

// ErrEmptyName is returned for names that normalize to nothing.
var ErrEmptyName = errors.New("restaurant name is empty after normalization")

// Resolve finds the restaurant an extracted name refers to, or creates a
// candidate:
//
//  1. trailing place names are stripped when something remains
//     ("Truffles Koramangala" -> "Truffles"), then the name is normalized
//     (NormalizeName);
//  2. existing, unmerged restaurants are searched with pg_trgm
//     word_similarity(name, name_norm) through the indexed "<%" operator
//     (pg_trgm.word_similarity_threshold = cfg.MinTrigramSimilarity for the
//     transaction);
//  3. ranking: region-compatible (same region, ancestor or descendant, or a
//     locality in the same city) first, then no region, then other
//     regions; within a rank highest word_similarity, then highest
//     similarity (prefers the closer full name), then lowest id;
//  4. the best match is used when it is region-compatible or either region
//     is unknown; otherwise (only same-name places in other cities) a
//     candidate is created in the item's region;
//  5. creation is idempotent through UNIQUE NULLS NOT DISTINCT
//     (name_norm, region_id): a concurrent or repeated call returns the
//     same row (Created=false the second time).
//
// q must be a transaction: the threshold GUC is set with is_local=true, and
// outside a transaction "<%" would use the pg_trgm default (0.6) and miss
// matches between MinTrigramSimilarity and 0.6.
func (rv *Resolver) Resolve(ctx context.Context, q db.DBTX, in ResolveInput) (Resolution, error) {
	var res Resolution
	display := CleanDisplayName(in.Name)
	words := NameWords(display)
	if rv.Gaz != nil {
		words = stripPlaceSuffix(rv.Gaz, words)
	}
	norm := strings.Join(words, " ")
	if norm == "" {
		return res, ErrEmptyName
	}
	if _, err := q.Exec(ctx, `SELECT set_config('pg_trgm.word_similarity_threshold', $1, true)`,
		strconv.FormatFloat(rv.Cfg.MinTrigramSimilarity, 'f', -1, 64)); err != nil {
		return res, fmt.Errorf("set word similarity threshold: %w", err)
	}
	rows, err := q.Query(ctx, `
		SELECT id, name, name_norm, COALESCE(region_id, 0), category, status, aliases, source_count,
		       word_similarity($1, name_norm)::float8, similarity($1, name_norm)::float8
		FROM restaurants
		WHERE $1 <% name_norm AND merged_into IS NULL AND word_similarity($1, name_norm) >= $2
		ORDER BY 9 DESC, 10 DESC, id
		LIMIT 50`, norm, rv.Cfg.MinTrigramSimilarity)
	if err != nil {
		return res, fmt.Errorf("resolve %q: %w", norm, err)
	}
	type cand struct {
		r         Restaurant
		wsim, sim float64
		compat    int
	}
	var best *cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.r.ID, &c.r.Name, &c.r.NameNorm, &c.r.RegionID, &c.r.Category, &c.r.Status,
			&c.r.Aliases, &c.r.SourceCount, &c.wsim, &c.sim); err != nil {
			rows.Close()
			return res, err
		}
		c.compat = regionCompat(rv.Gaz, in.RegionID, c.r.RegionID)
		if best == nil || c.compat > best.compat ||
			(c.compat == best.compat && (c.wsim > best.wsim || (c.wsim == best.wsim && c.sim > best.sim))) {
			cc := c
			best = &cc
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	if best != nil && best.compat > 0 {
		res.Restaurant, res.Similarity = best.r, round4(best.wsim)
		res.Rejected = best.r.Status == StatusRejected
		return res, nil
	}

	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if !categories[cat] {
		cat = "restaurant"
	}
	name := display
	if len(words) < len(NameWords(display)) {
		name = titleWords(display, words)
	}
	var region *int64
	if in.RegionID != 0 {
		region = &in.RegionID
	}
	r := Restaurant{Name: name, NameNorm: norm, RegionID: in.RegionID, Category: cat, Status: "candidate", Aliases: []string{}}
	err = q.QueryRow(ctx, `
		INSERT INTO restaurants (name, name_norm, region_id, category, status, confidence)
		VALUES ($1, $2, $3, $4, 'candidate', 0)
		ON CONFLICT ON CONSTRAINT restaurants_name_region_uq DO NOTHING
		RETURNING id`, name, norm, region, cat).Scan(&r.ID)
	switch {
	case err == nil:
		res.Restaurant, res.Similarity, res.Created = r, NeutralSimilarity, true
		return res, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return res, fmt.Errorf("create candidate %q: %w", norm, err)
	}
	err = q.QueryRow(ctx, `
		SELECT id, name, name_norm, COALESCE(region_id, 0), category, status, aliases, source_count
		FROM restaurants WHERE name_norm = $1 AND region_id IS NOT DISTINCT FROM $2`, norm, region).
		Scan(&r.ID, &r.Name, &r.NameNorm, &r.RegionID, &r.Category, &r.Status, &r.Aliases, &r.SourceCount)
	if err != nil {
		return res, fmt.Errorf("load existing %q: %w", norm, err)
	}
	res.Restaurant, res.Similarity, res.Rejected = r, 1, r.Status == StatusRejected
	return res, nil
}

// stripPlaceSuffix drops trailing words that form a region name or alias
// ("truffles koramangala" -> "truffles"), keeping at least one word.
func stripPlaceSuffix(g *geo.Gazetteer, words []string) []string {
	for {
		cut := 0
		for n := min(4, len(words)-1); n >= 1; n-- {
			if len(g.Lookup(strings.Join(words[len(words)-n:], " "))) > 0 {
				cut = n
				break
			}
		}
		if cut == 0 {
			return words
		}
		words = words[:len(words)-cut]
	}
}

// titleWords rebuilds a display name from the kept words of display, in
// their original spelling ("Truffles, Koramangala" -> "Truffles").
func titleWords(display string, keep []string) string {
	toks := pipeline.Tokenize(display)
	var parts []string
	k := 0
	for _, t := range toks {
		if k < len(keep) && t.Text == keep[k] {
			parts = append(parts, display[t.Start:t.End])
			k++
		}
	}
	if len(parts) == 0 {
		return display
	}
	return strings.Join(parts, " ")
}
