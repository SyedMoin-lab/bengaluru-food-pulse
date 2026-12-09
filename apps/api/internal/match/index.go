package match

import (
	"context"
	"fmt"
	"sync"
	"time"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/pipeline"
)

// Restaurant is a restaurants row as matching needs it.
type Restaurant struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	NameNorm    string   `json:"name_norm"`
	RegionID    int64    `json:"region_id,omitempty"` // 0 = none
	Category    string   `json:"category"`
	Status      string   `json:"status"`
	Aliases     []string `json:"aliases"`
	SourceCount int      `json:"source_count"`
}

// stopWords never start or end a fuzzy phrase and never form an alias on
// their own.
var stopWords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "to": true, "in": true,
	"on": true, "at": true, "for": true, "with": true, "from": true, "by": true, "is": true, "are": true,
	"was": true, "were": true, "be": true, "been": true, "it": true, "its": true, "this": true, "that": true,
	"these": true, "those": true, "i": true, "me": true, "my": true, "we": true, "our": true, "you": true,
	"your": true, "he": true, "she": true, "they": true, "them": true, "their": true, "there": true,
	"here": true, "what": true, "which": true, "who": true, "where": true, "when": true, "how": true,
	"why": true, "any": true, "some": true, "all": true, "best": true, "good": true, "great": true,
	"nice": true, "place": true, "places": true, "try": true, "tried": true, "go": true, "went": true,
	"visit": true, "visited": true, "near": true, "around": true, "also": true, "very": true,
	"really": true, "just": true, "like": true, "love": true, "not": true, "no": true, "yes": true,
	"so": true, "but": true, "if": true, "then": true, "than": true, "too": true, "more": true,
	"most": true, "much": true, "many": true, "one": true, "two": true, "new": true, "old": true,
	"got": true, "get": true, "have": true, "has": true, "had": true, "do": true, "does": true,
	"did": true, "can": true, "could": true, "would": true, "should": true, "will": true, "am": true,
	"bhai": true, "yaar": true, "hai": true, "ka": true, "ki": true, "ke": true, "mein": true, "aur": true,
	"http": true, "https": true, "www": true, "com": true, "amp": true, "s": true, "t": true, "edit": true,
}

// IsStopWord reports whether a folded word is a stop word.
func IsStopWord(w string) bool { return stopWords[w] }

func isNoiseWord(w string) bool { return stopWords[w] || foodWords[w] || genericWords[w] }

type aliasRef struct {
	ID      int64
	Acronym bool // three-letter pattern: the text must be upper case ("CTR", "MTR")
}

// Index is an in-memory copy of the approved restaurants for exact alias
// scanning (method alias). It is immutable and safe for concurrent use.
type Index struct {
	byID    map[int64]*Restaurant
	phrases *pipeline.PhraseIndex[aliasRef]
}

// NewIndex indexes the names, normalized names and aliases of rs.
// Patterns that would fire on ordinary words are skipped: one-word
// patterns shorter than three letters, stop/food/generic words alone, and
// all-digit words; three-letter one-word patterns only match upper-case
// text.
func NewIndex(rs []Restaurant) *Index {
	ix := &Index{byID: make(map[int64]*Restaurant, len(rs)), phrases: pipeline.NewPhraseIndex[aliasRef]()}
	for i := range rs {
		r := rs[i]
		ix.byID[r.ID] = &r
		seen := map[string]bool{}
		forms := [][]string{pipeline.TokenTexts(pipeline.Tokenize(r.Name)), NameWords(r.Name)}
		if r.NameNorm != "" {
			forms = append(forms, pipeline.TokenTexts(pipeline.Tokenize(r.NameNorm)))
		}
		for _, a := range r.Aliases {
			forms = append(forms, pipeline.TokenTexts(pipeline.Tokenize(a)), NameWords(a))
		}
		for _, words := range forms {
			ref, ok := aliasPattern(words)
			if !ok {
				continue
			}
			key := fmt.Sprint(words)
			if seen[key] {
				continue
			}
			seen[key] = true
			ref.ID = r.ID
			ix.phrases.AddWords(words, ref)
		}
	}
	return ix
}

func aliasPattern(words []string) (aliasRef, bool) {
	if len(words) == 0 {
		return aliasRef{}, false
	}
	noise := true
	for _, w := range words {
		if !isNoiseWord(w) {
			noise = false
			break
		}
	}
	if noise {
		return aliasRef{}, false
	}
	if len(words) == 1 {
		w := words[0]
		if len([]rune(w)) < 3 || allDigits(w) {
			return aliasRef{}, false
		}
		if len([]rune(w)) == 3 {
			return aliasRef{Acronym: true}, true
		}
	}
	return aliasRef{}, true
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Restaurant returns an indexed restaurant.
func (ix *Index) Restaurant(id int64) (*Restaurant, bool) {
	r, ok := ix.byID[id]
	return r, ok
}

// Len is the number of indexed restaurants.
func (ix *Index) Len() int { return len(ix.byID) }

// LoadIndex reads approved, unmerged restaurants.
func LoadIndex(ctx context.Context, q db.DBTX) (*Index, error) {
	rows, err := q.Query(ctx, `
		SELECT id, name, name_norm, COALESCE(region_id, 0), category, status, aliases, source_count
		FROM restaurants WHERE status = 'approved' AND merged_into IS NULL ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("load restaurant index: %w", err)
	}
	defer rows.Close()
	var rs []Restaurant
	for rows.Next() {
		var r Restaurant
		if err := rows.Scan(&r.ID, &r.Name, &r.NameNorm, &r.RegionID, &r.Category, &r.Status, &r.Aliases, &r.SourceCount); err != nil {
			return nil, err
		}
		rs = append(rs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return NewIndex(rs), nil
}

// DefaultIndexTTL is how long a loaded index is reused. Approvals (review
// queue, promotions) show up in alias scanning within this delay.
const DefaultIndexTTL = time.Minute

// IndexCache holds an Index and reloads it after ttl.
type IndexCache struct {
	q   db.DBTX
	ttl time.Duration

	mu sync.Mutex
	ix *Index
	at time.Time
}

// NewIndexCache returns a cache loading from q; ttl <= 0 reloads every call.
func NewIndexCache(q db.DBTX, ttl time.Duration) *IndexCache {
	return &IndexCache{q: q, ttl: ttl}
}

// Get returns the index, reloading it when stale; a failed reload returns
// the previous copy if there is one.
func (c *IndexCache) Get(ctx context.Context) (*Index, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ix != nil && c.ttl > 0 && time.Since(c.at) < c.ttl {
		return c.ix, nil
	}
	ix, err := LoadIndex(ctx, c.q)
	if err != nil {
		if c.ix != nil {
			return c.ix, nil
		}
		return nil, err
	}
	c.ix, c.at = ix, time.Now()
	return ix, nil
}

// Invalidate forces the next Get to reload.
func (c *IndexCache) Invalidate() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}
