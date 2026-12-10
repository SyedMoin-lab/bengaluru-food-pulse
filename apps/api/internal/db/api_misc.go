package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// RegionExists reports whether a region id exists.
func RegionExists(ctx context.Context, q DBTX, id int64) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM regions WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// RunExtra holds crawl_runs columns that db.Run does not carry.
type RunExtra struct {
	Purpose      string         `json:"purpose"`
	PromptID     *string        `json:"prompt_id"`
	PromptSHA256 *string        `json:"prompt_sha256"`
	JobCounts    map[string]int `json:"job_counts"`
}

// GetRunExtra reads purpose, prompt id/sha and crawl_jobs counts by status.
func GetRunExtra(ctx context.Context, q DBTX, runID int64) (RunExtra, error) {
	var e RunExtra
	err := q.QueryRow(ctx, `SELECT purpose, prompt_id, prompt_sha256 FROM crawl_runs WHERE id = $1`, runID).
		Scan(&e.Purpose, &e.PromptID, &e.PromptSHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	e.JobCounts = map[string]int{}
	rows, err := q.Query(ctx, `SELECT status, count(*) FROM crawl_jobs WHERE run_id = $1 GROUP BY status`, runID)
	if err != nil {
		return e, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return e, err
		}
		e.JobCounts[s] = n
	}
	return e, rows.Err()
}

// BudgetDay is one llm_budget_day row (zero-filled when absent).
type BudgetDay struct {
	Day         string  `json:"day"`
	CapUSD      float64 `json:"cap_usd"`
	ReservedUSD float64 `json:"reserved_usd"`
	SpentUSD    float64 `json:"spent_usd"`
	HasRow      bool    `json:"has_row"`
}

// BudgetDays returns n days ending at today (oldest first). Days without a
// row get defaultCap and zero spend.
func BudgetDays(ctx context.Context, q DBTX, today time.Time, n int, defaultCap float64) ([]BudgetDay, error) {
	rows, err := q.Query(ctx, `
		SELECT to_char(d::date, 'YYYY-MM-DD'),
		       COALESCE(b.cap_usd::float8, $3), COALESCE(b.reserved_usd::float8, 0), COALESCE(b.spent_usd::float8, 0),
		       b.day IS NOT NULL
		FROM generate_series($1::date - ($2::int - 1), $1::date, interval '1 day') d
		LEFT JOIN llm_budget_day b ON b.day = d::date
		ORDER BY d`, today, n, defaultCap)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BudgetDay
	for rows.Next() {
		var b BudgetDay
		if err := rows.Scan(&b.Day, &b.CapUSD, &b.ReservedUSD, &b.SpentUSD, &b.HasRow); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
