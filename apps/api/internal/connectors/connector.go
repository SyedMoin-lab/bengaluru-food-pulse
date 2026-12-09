// Package connectors defines the Connector interface every platform client
// implements, the fetch Budget, and the shared HTTP helpers: the honest
// User-Agent, the Reddit-domain guard, credential redaction, canonical
// source URLs, Retry-After parsing and the incremental paging helpers.
package connectors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"bengaluru-food-pulse/api/internal/model"
)

// Connector fetches one target incrementally.
type Connector interface {
	Platform() model.Platform
	// Fetch returns items, the raw payloads that held them and the cursor to
	// persist if (and only if) the caller commits them. It respects
	// b.MaxPages and b.MaxItems. Blocked states (quota, breaker, long rate
	// holds) come back as *ratelimit.BlockedError.
	Fetch(ctx context.Context, t model.Target, c model.Cursor, b Budget) (model.FetchResult, error)
}

// KnownFunc reports which external ids already exist as items of the
// connector's platform (backed by the items table in production).
type KnownFunc func(ctx context.Context, externalIDs []string) (map[string]bool, error)

// Budget limits one Fetch call.
type Budget struct {
	MaxPages int // target.budget_pages unless the run overrides it
	MaxItems int // target.budget_items unless the run overrides it (top-level items: posts/videos)
	// DateFrom, when set, is the earliest publish time the run asks for
	// (backfill and prompt runs). Without it the cursor watermark (minus the
	// overlap) or the initial lookback decides where paging stops.
	DateFrom *time.Time
	// Known backs the "under 10% new items" stop rule on search feeds. Nil
	// means every item counts as new.
	Known KnownFunc
	// Log carries run_id, job_id, platform and target attributes.
	Log *slog.Logger
}

// Logger returns b.Log or a discarding logger.
func (b Budget) Logger() *slog.Logger {
	if b.Log != nil {
		return b.Log
	}
	return slog.New(slog.DiscardHandler)
}

// Normalized fills zero limits with safe defaults.
func (b Budget) Normalized() Budget {
	if b.MaxPages <= 0 {
		b.MaxPages = 5
	}
	if b.MaxItems <= 0 {
		b.MaxItems = 200
	}
	return b
}

// Registry maps a platform to its connector. Platforms without credentials
// are absent.
type Registry map[model.Platform]Connector

// ErrNotConfigured means the platform has no credentials on this machine.
var ErrNotConfigured = errors.New("connector not configured")

// NotConfigured returns an ErrNotConfigured error naming what is missing.
func NotConfigured(p model.Platform, missing string) error {
	return fmt.Errorf("%w: %s (set %s in .env)", ErrNotConfigured, p, missing)
}

// SkipError means the target cannot run by policy (for example Instagram
// hashtag targets while instagram.hashtags_enabled is false). The fetch
// worker marks the crawl job skipped instead of failed.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return "skipped: " + e.Reason }

// PermanentError is an error retrying cannot fix (bad target value, invalid
// credentials, 4xx other than rate limits). The fetch worker fails the job
// without further River retries.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent wraps err as a *PermanentError.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsPermanent reports whether err (or what it wraps) is permanent.
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}
