package match

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"unicode/utf8"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/pipeline"
)

// Span kinds.
const (
	SpanRestaurant = "restaurant"
	SpanDish       = "dish"
)

// Span is one highlight in body_md. Offsets are half-open [Start, End):
// Start/End are BYTE offsets into the UTF-8 body_md (Go slicing:
// body_md[Start:End]); StartRune/EndRune are the same span in Unicode code
// points (JavaScript: Array.from(bodyMd).slice(startRune, endRune)).
type Span struct {
	Kind         string `json:"kind"`
	Text         string `json:"text"` // body_md[Start:End]
	Start        int    `json:"start"`
	End          int    `json:"end"`
	StartRune    int    `json:"start_rune"`
	EndRune      int    `json:"end_rune"`
	RestaurantID int64  `json:"restaurant_id,omitempty"`
}

// HighlightName is a restaurant and the names it may appear under.
type HighlightName struct {
	RestaurantID int64
	Names        []string // name, aliases (normalized variants are added automatically)
}

type hlRef struct {
	kind string
	id   int64
}

// mdLinkDestRe and the bare-URL scan mark text that must never be
// highlighted (a span inside a URL would break the link when rendered).
var mdLinkDestRe = regexp.MustCompile(`\]\([^)\s]*\)`)

func protectedRanges(md string) [][2]int {
	var out [][2]int
	for _, m := range mdLinkDestRe.FindAllStringIndex(md, -1) {
		out = append(out, [2]int{m[0], m[1]})
	}
	for i := 0; i < len(md); i++ {
		c := md[i]
		if c != 'h' && c != 'H' && c != 'w' && c != 'W' {
			continue
		}
		if end := pipeline.BareURLEnd(md, i); end > 0 {
			out = append(out, [2]int{i, end})
			i = end - 1
		}
	}
	return out
}

func overlaps(r [][2]int, a, b int) bool {
	for _, x := range r {
		if a < x[1] && x[0] < b {
			return true
		}
	}
	return false
}

// Highlights finds restaurant names and dishes in body_md, case- and
// accent-insensitively on word boundaries, longest match first (a
// restaurant name containing a dish word wins over the dish). Matches inside
// link destinations or bare URLs are skipped. The result is sorted by
// Start.
func Highlights(bodyMD string, restaurants []HighlightName, dishes []string) []Span {
	idx := pipeline.NewPhraseIndex[hlRef]()
	for _, r := range restaurants {
		for _, n := range r.Names {
			ref := hlRef{kind: SpanRestaurant, id: r.RestaurantID}
			for _, words := range [][]string{pipeline.TokenTexts(pipeline.Tokenize(n)), NameWords(n)} {
				// The restaurant is known to be mentioned, so short names
				// ("CTR") are highlighted in any case; noise-only forms are not.
				if _, ok := aliasPattern(words); ok {
					idx.AddWords(words, ref)
				}
			}
		}
	}
	for _, d := range dishes {
		idx.Add(d, hlRef{kind: SpanDish})
	}
	if idx.Len() == 0 {
		return []Span{}
	}
	prot := protectedRanges(bodyMD)
	toks := pipeline.Tokenize(bodyMD)
	ms := idx.FindAllFunc(toks, func(m pipeline.PhraseMatch[hlRef]) bool { return !overlaps(prot, m.Start, m.End) })
	out := make([]Span, 0, len(ms))
	for _, m := range ms {
		ref := m.Values[0]
		for _, v := range m.Values { // a restaurant beats a dish with the same words
			if v.kind == SpanRestaurant {
				ref = v
				break
			}
		}
		out = append(out, Span{
			Kind: ref.kind, Text: bodyMD[m.Start:m.End], Start: m.Start, End: m.End,
			StartRune: utf8.RuneCountInString(bodyMD[:m.Start]), EndRune: utf8.RuneCountInString(bodyMD[:m.End]),
			RestaurantID: ref.id,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// ItemHighlights loads an item's body_md and its approved or in-review
// mentions (with restaurant names, aliases and mention dishes) and returns
// Highlights. Lexicon dishes found in the text are highlighted too.
func ItemHighlights(ctx context.Context, q db.DBTX, itemID int64) ([]Span, error) {
	var bodyMD string
	if err := q.QueryRow(ctx, `SELECT COALESCE(body_md, '') FROM items WHERE id = $1`, itemID).Scan(&bodyMD); err != nil {
		return nil, fmt.Errorf("load body_md: %w", err)
	}
	rows, err := q.Query(ctx, `
		SELECT r.id, r.name, r.aliases, m.dishes
		FROM mentions m JOIN restaurants r ON r.id = m.restaurant_id
		WHERE m.item_id = $1 AND m.review_status IN ('approved', 'review')
		ORDER BY r.id`, itemID)
	if err != nil {
		return nil, fmt.Errorf("load mentions: %w", err)
	}
	defer rows.Close()
	var names []HighlightName
	var dishes []string
	for rows.Next() {
		var id int64
		var name string
		var aliases, ds []string
		if err := rows.Scan(&id, &name, &aliases, &ds); err != nil {
			return nil, err
		}
		names = append(names, HighlightName{RestaurantID: id, Names: append([]string{name}, aliases...)})
		dishes = append(dishes, ds...)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, d := range ScoreFood(pipeline.Tokenize(bodyMD)).Dishes {
		dishes = append(dishes, d.Dish)
	}
	return Highlights(bodyMD, names, unionSorted(dishes)), nil
}
