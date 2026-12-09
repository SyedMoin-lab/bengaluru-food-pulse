package db

import (
	"context"
	"fmt"
	"time"
)

// Additional quota metrics used by collection (see quota.go for the others).
const (
	// MetricCallsHourPrefix + "HH" (IST hour, 00-23) counts Instagram Graph
	// calls in that clock hour of the IST day, e.g. "calls_h14".
	MetricCallsHourPrefix = "calls_h"
)

// HourMetric returns the hourly metric name for an IST hour.
func HourMetric(hour int) string { return fmt.Sprintf("%s%02d", MetricCallsHourPrefix, hour) }

// KnownExternalIDs returns which of ids already exist as items of platform.
// Fetchers use it for the "under 10% new" stop rule on search feeds.
func KnownExternalIDs(ctx context.Context, q DBTX, platform string, ids []string) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT external_id FROM items WHERE platform = $1 AND external_id = ANY($2)`, platform, ids)
	if err != nil {
		return nil, fmt.Errorf("known external ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// RedditPostRef identifies a Reddit post item for the 48h re-fetch.
type RedditPostRef struct {
	ItemID     int64
	ExternalID string // t3_ fullname
	Subreddit  string
}

// RedditPostsDueForRefetch lists posts created at or before dueBefore (and
// after notBefore) that have not had their final-score re-fetch yet
// (metrics.final_at unset), oldest first.
func RedditPostsDueForRefetch(ctx context.Context, q DBTX, dueBefore, notBefore time.Time, limit int) ([]RedditPostRef, error) {
	rows, err := q.Query(ctx, `
		SELECT id, external_id, COALESCE(metrics->>'subreddit', '')
		FROM items
		WHERE platform = 'reddit' AND kind = 'post' AND deleted_at IS NULL
		  AND published_at <= $1 AND published_at >= $2
		  AND NOT (metrics ? 'final_at')
		ORDER BY published_at, id
		LIMIT $3`, dueBefore, notBefore, limit)
	if err != nil {
		return nil, fmt.Errorf("reddit posts due: %w", err)
	}
	defer rows.Close()
	var out []RedditPostRef
	for rows.Next() {
		var r RedditPostRef
		if err := rows.Scan(&r.ItemID, &r.ExternalID, &r.Subreddit); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RedditPostFinal reports whether a post already had its final re-fetch.
func RedditPostFinal(ctx context.Context, q DBTX, itemID int64) (bool, error) {
	var final bool
	err := q.QueryRow(ctx, `SELECT metrics ? 'final_at' FROM items WHERE id = $1`, itemID).Scan(&final)
	return final, err
}

// MarkRedditFinal stamps metrics.final_at on posts so the 48h re-fetch runs
// once per post, including posts the archive no longer returns.
func MarkRedditFinal(ctx context.Context, q DBTX, itemIDs []int64, at time.Time) error {
	if len(itemIDs) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `
		UPDATE items SET metrics = metrics || jsonb_build_object('final_at', $2::text)
		WHERE id = ANY($1) AND platform = 'reddit'`, itemIDs, at.UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("mark reddit final: %w", err)
	}
	return nil
}
