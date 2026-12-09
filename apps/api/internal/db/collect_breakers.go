package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Breaker states stored in platform_breakers.state.
const (
	BreakerClosed   = "closed"
	BreakerOpen     = "open"
	BreakerHalfOpen = "half_open"
	BreakerStopped  = "stopped"
)

// Breaker is one platform_breakers row: the persisted circuit-breaker and
// rate-penalty state of a platform, shared by every worker of that platform.
type Breaker struct {
	Platform            string     `json:"platform"`
	State               string     `json:"state"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	PausedUntil         *time.Time `json:"paused_until"`
	PausesDay           *time.Time `json:"pauses_day"` // IST day as midnight UTC (config.Day)
	PausesToday         int        `json:"pauses_today"`
	RateFactor          float64    `json:"rate_factor"` // 1 = full rate, 0.5 = halved after a 429
	RateFactorUntil     *time.Time `json:"rate_factor_until"`
	BlockedUntil        *time.Time `json:"blocked_until"` // short hold: 429 reset, backoff step, provider quota
	LastError           string     `json:"last_error,omitempty"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// NewBreaker returns the default (closed, full-rate) state for a platform.
func NewBreaker(platform string) Breaker {
	return Breaker{Platform: platform, State: BreakerClosed, RateFactor: 1}
}

const breakerCols = `platform, state, consecutive_failures, paused_until, pauses_day, pauses_today,
	rate_factor::float8, rate_factor_until, blocked_until, COALESCE(last_error, ''), updated_at`

func scanBreaker(row pgx.Row) (Breaker, error) {
	var b Breaker
	err := row.Scan(&b.Platform, &b.State, &b.ConsecutiveFailures, &b.PausedUntil, &b.PausesDay, &b.PausesToday,
		&b.RateFactor, &b.RateFactorUntil, &b.BlockedUntil, &b.LastError, &b.UpdatedAt)
	return b, err
}

// GetBreaker loads a platform's breaker row; ok is false when none exists.
func GetBreaker(ctx context.Context, q DBTX, platform string) (Breaker, bool, error) {
	b, err := scanBreaker(q.QueryRow(ctx, `SELECT `+breakerCols+` FROM platform_breakers WHERE platform = $1`, platform))
	if errors.Is(err, pgx.ErrNoRows) {
		return NewBreaker(platform), false, nil
	}
	if err != nil {
		return b, false, fmt.Errorf("get breaker %s: %w", platform, err)
	}
	return b, true, nil
}

// SaveBreaker writes the whole breaker state (upsert).
func SaveBreaker(ctx context.Context, q DBTX, b Breaker) error {
	if b.State == "" {
		b.State = BreakerClosed
	}
	if b.RateFactor <= 0 {
		b.RateFactor = 1
	}
	_, err := q.Exec(ctx, `
		INSERT INTO platform_breakers (platform, state, consecutive_failures, paused_until, pauses_day, pauses_today,
		                               rate_factor, rate_factor_until, blocked_until, last_error, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''), now())
		ON CONFLICT (platform) DO UPDATE SET
		    state                = EXCLUDED.state,
		    consecutive_failures = EXCLUDED.consecutive_failures,
		    paused_until         = EXCLUDED.paused_until,
		    pauses_day           = EXCLUDED.pauses_day,
		    pauses_today         = EXCLUDED.pauses_today,
		    rate_factor          = EXCLUDED.rate_factor,
		    rate_factor_until    = EXCLUDED.rate_factor_until,
		    blocked_until        = EXCLUDED.blocked_until,
		    last_error           = EXCLUDED.last_error,
		    updated_at           = now()`,
		b.Platform, b.State, b.ConsecutiveFailures, b.PausedUntil, b.PausesDay, b.PausesToday,
		b.RateFactor, b.RateFactorUntil, b.BlockedUntil, b.LastError)
	if err != nil {
		return fmt.Errorf("save breaker %s: %w", b.Platform, err)
	}
	return nil
}

// ListBreakers returns every stored breaker row ordered by platform.
func ListBreakers(ctx context.Context, q DBTX) ([]Breaker, error) {
	rows, err := q.Query(ctx, `SELECT `+breakerCols+` FROM platform_breakers ORDER BY platform`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Breaker
	for rows.Next() {
		b, err := scanBreaker(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
