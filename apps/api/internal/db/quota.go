package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Quota metric names used in quota_usage.
const (
	MetricRequests     = "requests"      // arctic shift requests / IG calls
	MetricUnits        = "units"         // YouTube quota units
	MetricSearchCalls  = "search_calls"  // YouTube search.list calls
	MetricCommentTrees = "comment_trees" // Arctic Shift comment tree fetches
)

// ErrQuotaExceeded means the increment would push usage past the cap.
var ErrQuotaExceeded = errors.New("quota exceeded")

// AddQuota atomically adds n to (day, platform, metric) only if the result
// stays within limit (limit <= 0 means unlimited). It returns the new total.
// On ErrQuotaExceeded nothing is recorded.
func AddQuota(ctx context.Context, q DBTX, day time.Time, platform, metric string, n, limit int64) (int64, error) {
	if n < 0 {
		return 0, errors.New("AddQuota: n must be >= 0")
	}
	if limit > 0 && n > limit {
		return 0, ErrQuotaExceeded
	}
	var used int64
	err := q.QueryRow(ctx, `
		INSERT INTO quota_usage (day, platform, metric, used) VALUES ($1, $2, $3, $4)
		ON CONFLICT ON CONSTRAINT quota_usage_pk DO UPDATE SET used = quota_usage.used + EXCLUDED.used
		WHERE $5::bigint <= 0 OR quota_usage.used + EXCLUDED.used <= $5::bigint
		RETURNING used`, day, platform, metric, n, limit).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrQuotaExceeded
	}
	if err != nil {
		return 0, fmt.Errorf("add quota %s/%s: %w", platform, metric, err)
	}
	return used, nil
}

// GetQuota returns usage for one metric on one day (0 if none).
func GetQuota(ctx context.Context, q DBTX, day time.Time, platform, metric string) (int64, error) {
	var used int64
	err := q.QueryRow(ctx, `SELECT used FROM quota_usage WHERE day = $1 AND platform = $2 AND metric = $3`,
		day, platform, metric).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return used, err
}

type QuotaRow struct {
	Day      time.Time `json:"day"`
	Platform string    `json:"platform"`
	Metric   string    `json:"metric"`
	Used     int64     `json:"used"`
}

// QuotaForDay lists every metric recorded on day.
func QuotaForDay(ctx context.Context, q DBTX, day time.Time) ([]QuotaRow, error) {
	rows, err := q.Query(ctx, `SELECT day, platform, metric, used FROM quota_usage WHERE day = $1 ORDER BY platform, metric`, day)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[QuotaRow])
}
