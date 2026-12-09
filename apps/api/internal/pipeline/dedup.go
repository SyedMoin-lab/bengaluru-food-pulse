package pipeline

import (
	"context"
	"strings"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
)

// MinDedupWords: texts with fewer words ("Thanks!", "[deleted]") are not
// deduplicated at all. They would otherwise all be marked duplicates of one
// another across unrelated threads, which carries no information.
const MinDedupWords = 3

// dedupLimit bounds the candidate list. When it is reached, stale-duplicate
// cleanup is skipped (it needs the complete list).
const dedupLimit = 1000

// DedupResult is the near-duplicate decision for one item. "Earliest" means
// the lowest item id (ids grow with first_seen_at).
type DedupResult struct {
	// DuplicateOf is the earliest item this one duplicates (nil = original).
	DuplicateOf *int64
	// Root is DuplicateOf, or the item itself when it is the original.
	Root int64
	// Method is the lookup used: "simhash" (long texts) or "trigram" (short
	// texts); both also match an identical content_hash. "" means the text was
	// too short to deduplicate (fewer than MinDedupWords words).
	Method string
	// Candidates are all items found as duplicates (any id).
	Candidates []int64
	// Repoint are later items (id > this one) found as duplicates whose root
	// is later than Root: they are re-pointed at Root. This covers the race
	// where a later copy was processed before the earlier original.
	Repoint   []int64
	Truncated bool
}

// FindDuplicates decides whether out (the pipeline output of itemID) is a
// near-duplicate of an existing item:
//
//   - texts with >= cfg.ShortTextWords words: same content_hash, or simhash
//     Hamming distance <= cfg.MaxHamming (via the band columns);
//   - shorter texts: same content_hash, or pg_trgm similarity(body_text)
//     >= cfg.ShortTextSimilarity (index arm) and similarity(title + body)
//     >= the same threshold (so short bodies under different titles are not
//     merged).
//
// Call it inside the process write lock (db.LockProcessWrites) so concurrent
// copies see each other.
func FindDuplicates(ctx context.Context, q db.DBTX, cfg config.Dedup, itemID int64, title string, out Output) (DedupResult, error) {
	res := DedupResult{Root: itemID}
	if out.WordCount < MinDedupWords {
		return res, nil
	}
	d := db.DupQuery{ItemID: itemID, ContentHash: out.ContentHash, Limit: dedupLimit}
	long := out.WordCount >= cfg.ShortTextWords && out.HasSimhash()
	if long {
		res.Method = "simhash"
		d.Long = true
		d.Simhash = int64(out.Simhash)
		for i, b := range Bands(out.Simhash) {
			d.Bands[i] = int32(b)
		}
		d.MaxHamming = cfg.MaxHamming
	} else {
		res.Method = "trigram"
		d.ShortWords = cfg.ShortTextWords
		d.ShortBody = strings.TrimSpace(out.BodyText)
		d.ShortFull = strings.TrimSpace(title + " " + out.BodyText)
		d.ShortSimilarity = cfg.ShortTextSimilarity
	}
	cands, err := db.FindDuplicateCandidates(ctx, q, d)
	if err != nil {
		return res, err
	}
	res.Truncated = len(cands) >= dedupLimit
	root := itemID
	for _, c := range cands {
		res.Candidates = append(res.Candidates, c.ID)
		r := c.ID
		if c.DuplicateOf != nil {
			r = *c.DuplicateOf
		}
		if r < root {
			root = r
		}
	}
	if len(cands) == 0 {
		return res, nil
	}
	res.Root = root
	if root != itemID {
		res.DuplicateOf = &root
	}
	for _, c := range cands {
		if c.ID <= itemID || c.ID == root {
			continue
		}
		if c.DuplicateOf == nil || *c.DuplicateOf > root {
			res.Repoint = append(res.Repoint, c.ID)
		}
	}
	return res, nil
}

// ApplyDedup writes a decision: the item's own duplicate_of, later copies
// re-pointed at the root, and items that pointed at this one but are no
// longer near-duplicates un-marked. It returns the ids whose duplicate_of
// changed (this item included), so the caller can refresh counts that
// depend on duplicate roots (restaurants.source_count). Call it before
// writing mentions of this item, so their source counts see its root.
func ApplyDedup(ctx context.Context, q db.DBTX, itemID int64, r DedupResult) ([]int64, error) {
	var changed []int64
	self, err := db.SetItemDuplicate(ctx, q, itemID, r.DuplicateOf)
	if err != nil {
		return nil, err
	}
	if self {
		changed = append(changed, itemID)
	}
	if !r.Truncated {
		cleared, err := db.ClearStaleDuplicates(ctx, q, itemID, r.Candidates)
		if err != nil {
			return nil, err
		}
		changed = append(changed, cleared...)
	}
	repointed, err := db.SetDuplicateOf(ctx, q, r.Repoint, r.Root)
	if err != nil {
		return nil, err
	}
	return append(changed, repointed...), nil
}
