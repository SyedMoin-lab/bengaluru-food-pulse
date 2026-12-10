package db

import (
	"context"
	"fmt"
	"time"
)

// Run purposes (crawl_runs.purpose, migration 00010).
const (
	PurposeFull       = "full"        // schedule, catch-up, manual and prompt runs
	PurposeRedditPoll = "reddit_poll" // ~20-minute Reddit polling runs
)

// SetRunPurpose marks a run's purpose and mirrors it into stats.purpose so the
// API shows it without reading the new column.
func SetRunPurpose(ctx context.Context, q DBTX, runID int64, purpose string) error {
	_, err := q.Exec(ctx, `
		UPDATE crawl_runs SET purpose = $2, stats = stats || jsonb_build_object('purpose', $2::text)
		WHERE id = $1`, runID, purpose)
	if err != nil {
		return fmt.Errorf("set run purpose: %w", err)
	}
	return nil
}

// RunPurpose returns a run's purpose.
func RunPurpose(ctx context.Context, q DBTX, runID int64) (string, error) {
	var p string
	err := q.QueryRow(ctx, `SELECT purpose FROM crawl_runs WHERE id = $1`, runID).Scan(&p)
	return p, err
}

// LastFullRunAt returns the newest created_at among full (non-poll) runs with
// the given triggers, or nil when there is none. The startup catch-up uses it
// with the schedule and catchup triggers.
func LastFullRunAt(ctx context.Context, q DBTX, triggers ...string) (*time.Time, error) {
	var t *time.Time
	err := q.QueryRow(ctx, `
		SELECT max(created_at) FROM crawl_runs
		WHERE trigger = ANY($1) AND purpose = 'full'`, triggers).Scan(&t)
	if err != nil {
		return nil, fmt.Errorf("last full run: %w", err)
	}
	return t, nil
}

// RedditPollCandidates lists enabled Reddit targets that have no live or
// successful crawl job created since `since` (the start of the current UTC
// clock hour, matching River's per-hour uniqueness), least recently fetched
// first.
func RedditPollCandidates(ctx context.Context, q DBTX, since time.Time) ([]int64, error) {
	rows, err := q.Query(ctx, `
		SELECT t.id
		FROM targets t
		LEFT JOIN source_cursors c ON c.target_id = t.id
		WHERE t.platform = 'reddit' AND t.enabled
		  AND NOT EXISTS (
		      SELECT 1 FROM crawl_jobs j
		      WHERE j.target_id = t.id AND j.created_at >= $1
		        AND j.status IN ('queued','running','snoozed','succeeded'))
		ORDER BY c.updated_at ASC NULLS FIRST, t.id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
