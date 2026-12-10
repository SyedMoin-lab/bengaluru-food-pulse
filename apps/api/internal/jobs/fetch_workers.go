package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/connectors/arcticshift"
	"food-pulse/api/internal/connectors/instagram"
	"food-pulse/api/internal/connectors/youtube"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/events"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

// Deps.Extra keys owned by collection. Tests (or main) may preset
// ExtraConnectors / ExtraGates before NewClient to inject fakes.
const (
	ExtraConnectors = "collect.connectors" // connectors.Registry
	ExtraGates      = "collect.gates"      // ratelimit.Gates (one per platform, process-wide)
	extraCollect    = "collect.state"      // *collectDeps
)

// collectDeps is built once per Deps and shared by every collection worker.
type collectDeps struct {
	reg     connectors.Registry
	gates   ratelimit.Gates
	missing map[model.Platform]error // why a platform has no connector
}

// redditArchive is what the comment-tree and re-fetch jobs need from the
// Arctic Shift connector.
type redditArchive interface {
	connectors.Connector
	CommentTree(ctx context.Context, postID, subreddit string, log *slog.Logger) (model.FetchResult, error)
	PostsByIDs(ctx context.Context, fullnames []string, log *slog.Logger) (model.FetchResult, error)
}

// youtubeRefresher is what the 30-day refresh job needs.
type youtubeRefresher interface {
	RefreshVideos(ctx context.Context, ids []string, log *slog.Logger) (model.FetchResult, []string, error)
	RefreshComments(ctx context.Context, ids []string, log *slog.Logger) (model.FetchResult, []string, error)
	BaseURL() string
}

func (c *collectDeps) notConfigured(p model.Platform) error {
	if err, ok := c.missing[p]; ok && err != nil {
		return err
	}
	return fmt.Errorf("%w: no connector registered for %s", connectors.ErrNotConfigured, p)
}

func (c *collectDeps) archive() (redditArchive, error) {
	a, ok := c.reg[model.Reddit].(redditArchive)
	if !ok {
		return nil, c.notConfigured(model.Reddit)
	}
	return a, nil
}

// collectFrom returns (building once) the connector registry and gates.
func collectFrom(d *Deps) (*collectDeps, error) {
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	if c, ok := d.Extra[extraCollect].(*collectDeps); ok {
		return c, nil
	}
	c := &collectDeps{missing: map[model.Platform]error{}}
	if g, ok := d.Extra[ExtraGates].(ratelimit.Gates); ok {
		c.gates = g
	} else {
		store := ratelimit.DBStore{Q: d.Pool}
		c.gates = ratelimit.NewGates(d.Cfg, ratelimit.GateOptions{
			Clock: ratelimit.RealClock{}, Quota: store, Breakers: store, Log: d.Log,
			OnChange: func(b db.Breaker) { publishBreaker(d, b) },
		})
		d.Extra[ExtraGates] = c.gates
	}
	if r, ok := d.Extra[ExtraConnectors].(connectors.Registry); ok {
		c.reg = r
	} else {
		reg, missing, err := buildRegistry(d, c.gates)
		if err != nil {
			return nil, err
		}
		c.reg, c.missing = reg, missing
		d.Extra[ExtraConnectors] = reg
	}
	d.Extra[extraCollect] = c
	return c, nil
}

// buildRegistry creates the real connectors. YouTube and Instagram are left
// out (with the reason recorded) when their credentials are empty.
func buildRegistry(d *Deps, gates ratelimit.Gates) (connectors.Registry, map[model.Platform]error, error) {
	cfg := d.Cfg
	reg := connectors.Registry{}
	missing := map[model.Platform]error{}
	hc := connectors.NewHTTPClient(cfg.ArcticShift.RequestTimeout.Duration, cfg.Env.ContactEmail, nil)

	as, err := arcticshift.New(arcticshift.Options{
		BaseURL: cfg.ArcticShift.BaseURL, HTTP: hc, ContactEmail: cfg.Env.ContactEmail, Gate: gates[model.Reddit],
		Config: cfg.ArcticShift, Overlap: cfg.Incremental.Overlap.Duration,
		InitialLookback: cfg.Incremental.InitialLookback.Duration, Log: d.Log,
	})
	if err != nil {
		return nil, nil, err
	}
	reg[model.Reddit] = as

	yt, err := youtube.New(youtube.Options{
		BaseURL: cfg.YouTube.BaseURL, APIKey: cfg.Env.YouTubeAPIKey, HTTP: hc, ContactEmail: cfg.Env.ContactEmail,
		Gate: gates[model.YouTube], Config: cfg.YouTube, Incremental: cfg.Incremental, Log: d.Log,
	})
	switch {
	case errors.Is(err, connectors.ErrNotConfigured):
		missing[model.YouTube] = err
		d.Log.Info("youtube connector not registered", "reason", err.Error())
	case err != nil:
		return nil, nil, err
	default:
		reg[model.YouTube] = yt
	}

	ig, err := instagram.New(instagram.Options{
		BaseURL: cfg.Instagram.GraphBaseURL, Version: cfg.Instagram.GraphVersion, AccountID: cfg.Env.IGBusinessAccountID,
		Token: cfg.Env.MetaAccessToken, HTTP: hc, ContactEmail: cfg.Env.ContactEmail, Gate: gates[model.Instagram],
		Config: cfg.Instagram, Incremental: cfg.Incremental, Log: d.Log,
	})
	switch {
	case errors.Is(err, connectors.ErrNotConfigured):
		missing[model.Instagram] = err
		d.Log.Info("instagram connector not registered", "reason", err.Error())
	case err != nil:
		return nil, nil, err
	default:
		reg[model.Instagram] = ig
	}
	return reg, missing, nil
}

func publishBreaker(d *Deps, b db.Breaker) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data := map[string]any{"consecutive_failures": b.ConsecutiveFailures, "pauses_today": b.PausesToday,
		"rate_factor": b.RateFactor}
	if b.PausedUntil != nil {
		data["paused_until"] = b.PausedUntil
	}
	if b.BlockedUntil != nil {
		data["blocked_until"] = b.BlockedUntil
	}
	if err := events.Publish(ctx, d.Pool, events.Event{Type: events.TypeBreaker, Platform: b.Platform, Status: b.State,
		Error: b.LastError, Data: data}); err != nil {
		d.Log.Warn("publish breaker event", "platform", b.Platform, "err", err)
	}
}

// addFetchWorkers registers every collection worker: fetch_target, the
// Reddit comment-tree and 48h re-fetch jobs, the YouTube policy refresh, and
// the scheduler's scheduled_run and reddit_poll jobs.
func addFetchWorkers(w *river.Workers, d *Deps) error {
	c, err := collectFrom(d)
	if err != nil {
		return err
	}
	if d.Cfg.Env.AuthorHashSalt == "" {
		d.Log.Warn("AUTHOR_HASH_SALT is empty: fetch jobs will refuse to store items until it is set")
	}
	for _, add := range []func() error{
		func() error { return river.AddWorkerSafely(w, &fetchWorker{d: d, col: c}) },
		func() error { return river.AddWorkerSafely(w, &commentTreeWorker{d: d, col: c}) },
		func() error { return river.AddWorkerSafely(w, &redditRefetchWorker{d: d, col: c}) },
		func() error { return river.AddWorkerSafely(w, &youtubeRefreshWorker{d: d, col: c}) },
		func() error { return river.AddWorkerSafely(w, &scheduledRunWorker{d: d}) },
		func() error { return river.AddWorkerSafely(w, &redditPollWorker{d: d, col: c}) },
	} {
		if err := add(); err != nil {
			return err
		}
	}
	return nil
}

// workerClient returns the injected client (tests) or the River client of
// the work context.
func workerClient(ctx context.Context, c *Client) (*Client, error) {
	if c != nil {
		return c, nil
	}
	return river.ClientFromContextSafely[pgx.Tx](ctx)
}
