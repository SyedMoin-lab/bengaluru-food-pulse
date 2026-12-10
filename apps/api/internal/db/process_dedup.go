package db

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// DupCandidate is an item that looks like a duplicate of the one being
// processed.
type DupCandidate struct {
	ID          int64
	DuplicateOf *int64
}

// DupQuery describes a near-duplicate lookup.
type DupQuery struct {
	ItemID      int64
	ContentHash []byte

	// Long texts: simhash band lookup, then exact Hamming distance.
	Long       bool
	Simhash    int64
	Bands      [4]int32
	MaxHamming int

	// Short texts: exact hash or pg_trgm similarity on body_text.
	ShortWords      int     // cfg.Dedup.ShortTextWords (inlined so the partial index applies)
	ShortBody       string  // body_text; "" disables the trigram arm
	ShortFull       string  // title + " " + body_text, the text actually compared
	ShortSimilarity float64 // cfg.Dedup.ShortTextSimilarity

	Limit int
}

// FindDuplicateCandidates returns items (other than ItemID, not deleted)
// that share the content hash or are near-duplicates, lowest id first.
//
// Long texts use the four simhash bands (btree indexes; Hamming <= 3 implies
// one equal band) and then filter by bit_count(simhash XOR h) <= MaxHamming.
// Short texts use the partial GIN trigram index on body_text
// (WHERE word_count < 50) through the % operator with
// pg_trgm.similarity_threshold set for this transaction, then require the
// similarity of title + body to reach ShortSimilarity as well.
func FindDuplicateCandidates(ctx context.Context, q DBTX, d DupQuery) ([]DupCandidate, error) {
	if d.Limit <= 0 {
		d.Limit = 1000
	}
	var rows pgx.Rows
	var err error
	if d.Long {
		rows, err = q.Query(ctx, `
			SELECT id, duplicate_of FROM items
			WHERE id <> $1 AND deleted_at IS NULL AND (
			    content_hash = $2
			    OR ((sim_b0 = $3 OR sim_b1 = $4 OR sim_b2 = $5 OR sim_b3 = $6)
			        AND bit_count((simhash # $7::bigint)::bit(64)) <= $8)
			)
			ORDER BY id LIMIT $9`,
			d.ItemID, d.ContentHash, d.Bands[0], d.Bands[1], d.Bands[2], d.Bands[3], d.Simhash, d.MaxHamming, d.Limit)
	} else {
		if _, err := q.Exec(ctx, `SELECT set_config('pg_trgm.similarity_threshold', $1, true)`,
			strconv.FormatFloat(d.ShortSimilarity, 'f', -1, 64)); err != nil {
			return nil, fmt.Errorf("set similarity threshold: %w", err)
		}
		// ShortWords is an int from config, inlined as a literal: a constant
		// lets the planner prove the partial index predicate (word_count < 50).
		rows, err = q.Query(ctx, fmt.Sprintf(`
			SELECT id, duplicate_of FROM items
			WHERE id <> $1 AND deleted_at IS NULL AND (
			    content_hash = $2
			    OR ($3 <> '' AND word_count < %d AND body_text %% $3
			        AND similarity(COALESCE(title, '') || ' ' || body_text, $4) >= $5)
			)
			ORDER BY id LIMIT $6`, d.ShortWords),
			d.ItemID, d.ContentHash, d.ShortBody, d.ShortFull, d.ShortSimilarity, d.Limit)
	}
	if err != nil {
		return nil, fmt.Errorf("duplicate candidates for item %d: %w", d.ItemID, err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DupCandidate, error) {
		var c DupCandidate
		err := r.Scan(&c.ID, &c.DuplicateOf)
		return c, err
	})
}

// SetDuplicateOf points ids at root and returns the ids it changed (rows
// already pointing there are left untouched).
func SetDuplicateOf(ctx context.Context, q DBTX, ids []int64, root int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `UPDATE items SET duplicate_of = $2 WHERE id = ANY($1) AND duplicate_of IS DISTINCT FROM $2
		RETURNING id`, ids, root)
	if err != nil {
		return nil, fmt.Errorf("set duplicate_of: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// SetItemDuplicate writes one item's own duplicate_of (nil = original) and
// reports whether it changed.
func SetItemDuplicate(ctx context.Context, q DBTX, itemID int64, dupOf *int64) (bool, error) {
	tag, err := q.Exec(ctx, `UPDATE items SET duplicate_of = $2 WHERE id = $1 AND duplicate_of IS DISTINCT FROM $2`, itemID, dupOf)
	if err != nil {
		return false, fmt.Errorf("set item duplicate_of: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ClearStaleDuplicates un-marks items that point at self but are no longer
// among its duplicate candidates (self's text changed). It returns the ids
// it un-marked.
func ClearStaleDuplicates(ctx context.Context, q DBTX, self int64, keep []int64) ([]int64, error) {
	if keep == nil {
		keep = []int64{}
	}
	rows, err := q.Query(ctx, `UPDATE items SET duplicate_of = NULL WHERE duplicate_of = $1 AND NOT (id = ANY($2))
		RETURNING id`, self, keep)
	if err != nil {
		return nil, fmt.Errorf("clear stale duplicates: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
