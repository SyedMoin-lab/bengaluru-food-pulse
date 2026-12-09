// Package match links items to restaurants: name normalization, exact alias
// and fuzzy (pg_trgm) matching, candidate creation, confidence scoring,
// routing to the review queue, mention upserts and match highlights.
package match

import (
	"strings"

	"bengaluru-food-pulse/api/internal/pipeline"
)

// genericWords are dropped from restaurant names before matching: they say
// what kind of place it is, not which one ("Meghana Foods" and "Meghana's"
// are the same place). "and" is dropped too so "Bread & Butter" and "Bread
// and Butter" normalize alike ("&" is punctuation to the tokenizer).
var genericWords = map[string]bool{
	"the": true, "and": true, "cafe": true, "caffe": true, "cafes": true, "bakery": true, "bakers": true,
	"bakehouse": true, "restaurant": true, "restaurants": true, "resto": true, "kitchen": true, "bar": true,
	"pub": true, "brewery": true, "brewpub": true, "bistro": true, "eatery": true, "diner": true,
	"hotel": true, "foods": true, "pvt": true, "ltd": true, "llp": true, "co": true,
}

// IsGenericWord reports whether a folded word is dropped by NormalizeName.
func IsGenericWord(w string) bool { return genericWords[w] }

// NameWords returns the folded words of a restaurant name with generic words
// removed. If nothing would remain ("The Bakery"), the folded words are kept
// as they are.
func NameWords(name string) []string {
	words := pipeline.TokenTexts(pipeline.Tokenize(pipeline.UnescapeEntities(name)))
	kept := make([]string, 0, len(words))
	for _, w := range words {
		if !genericWords[w] {
			kept = append(kept, w)
		}
	}
	if len(kept) == 0 {
		return words
	}
	return kept
}

// NormalizeName is restaurants.name_norm: NFKC/NFKD folding, lower case,
// accents removed ("Café" -> "cafe"), possessive "'s" dropped, punctuation
// removed, generic words dropped, single spaces. Every writer of name_norm
// must use it so Go-side and SQL-side matching agree.
func NormalizeName(name string) string { return strings.Join(NameWords(name), " ") }

// CleanDisplayName tidies a name for restaurants.name (NFKC, one line,
// single spaces).
func CleanDisplayName(name string) string {
	return strings.Join(strings.Fields(pipeline.NormalizeText(pipeline.UnescapeEntities(name))), " ")
}
