package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v5"
	"golang.org/x/time/rate"

	"bengaluru-food-pulse/api/internal/db"
)

// GateConfig describes one platform's limits and breaker policy.
type GateConfig struct {
	Platform string
	Location *time.Location // day/hour boundaries for caps (Asia/Kolkata)

	// Spacing: at least MinInterval between requests plus 0..MaxJitter.
	MinInterval time.Duration
	MaxJitter   time.Duration

	// Token buckets (golang.org/x/time/rate). Zero disables a bucket.
	PerSecond float64
	BurstSec  int
	PerMinute int // burst 1: never more than PerMinute in any 60s window
	PerHour   int // burst 1

	// Breaker: FailuresBeforePause failures in a row open it for PauseFor;
	// the PausesBeforeStop-th pause in a day stops the platform until the
	// next local midnight.
	FailuresBeforePause int
	PauseFor            time.Duration
	PausesBeforeStop    int

	// NewBackOff builds the per-failure backoff (StepBackOff for Arctic
	// Shift, exponential for YouTube/Instagram).
	NewBackOff func() backoff.BackOff

	// After a 429: hold until reset + ResetExtraMin..ResetExtraMax, then run
	// at PenaltyFactor of the normal rate for PenaltyFor.
	PenaltyFactor float64
	PenaltyFor    time.Duration
	ResetExtraMin time.Duration
	ResetExtraMax time.Duration
	DefaultReset  time.Duration // used when a 429 carries no reset header

	// Waits longer than this are returned as *BlockedError (the job snoozes)
	// instead of being slept inside the worker.
	MaxInlineWait time.Duration
}

// GateOptions are the gate's collaborators.
type GateOptions struct {
	Clock    Clock
	Quota    QuotaStore
	Breakers BreakerStore
	Log      *slog.Logger
	// OnChange is called after every persisted breaker change (for events).
	OnChange func(db.Breaker)
	// Rand returns [0,1) for jitter; math/rand/v2 by default.
	Rand func() float64
}

type bucket struct {
	lim  *rate.Limiter
	base rate.Limit
}

// Gate admits requests for one platform. Safe for concurrent use; one Gate
// per platform per process.
type Gate struct {
	cfg  GateConfig
	opts GateOptions

	mu      sync.Mutex
	loaded  bool
	st      db.Breaker
	factor  float64
	lastAt  time.Time
	buckets []bucket
	bo      backoff.BackOff
}

// NewGate builds a gate. Breaker state is loaded lazily from the store.
func NewGate(cfg GateConfig, o GateOptions) *Gate {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	if o.Clock == nil {
		o.Clock = RealClock{}
	}
	if o.Quota == nil || o.Breakers == nil {
		m := NewMemStore()
		if o.Quota == nil {
			o.Quota = m
		}
		if o.Breakers == nil {
			o.Breakers = m
		}
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Rand == nil {
		o.Rand = rand.Float64
	}
	g := &Gate{cfg: cfg, opts: o, factor: 1}
	if cfg.PerSecond > 0 {
		b := max(1, cfg.BurstSec)
		g.buckets = append(g.buckets, bucket{rate.NewLimiter(rate.Limit(cfg.PerSecond), b), rate.Limit(cfg.PerSecond)})
	}
	if cfg.PerMinute > 0 {
		l := rate.Limit(float64(cfg.PerMinute) / 60)
		g.buckets = append(g.buckets, bucket{rate.NewLimiter(l, 1), l})
	}
	if cfg.PerHour > 0 {
		l := rate.Limit(float64(cfg.PerHour) / 3600)
		g.buckets = append(g.buckets, bucket{rate.NewLimiter(l, 1), l})
	}
	if cfg.NewBackOff != nil {
		g.bo = cfg.NewBackOff()
	} else {
		g.bo = &backoff.ZeroBackOff{}
	}
	return g
}

// Platform returns the platform name.
func (g *Gate) Platform() string { return g.cfg.Platform }

// Config returns the gate configuration.
func (g *Gate) Config() GateConfig { return g.cfg }

// Clock returns the gate's clock (connectors use it for timestamps).
func (g *Gate) Clock() Clock { return g.opts.Clock }

func (g *Gate) blocked(kind string, until time.Time, reason string) *BlockedError {
	return &BlockedError{Platform: g.cfg.Platform, Kind: kind, Until: until, Reason: reason}
}

func (g *Gate) ensureLoadedLocked(ctx context.Context) error {
	if g.loaded {
		return nil
	}
	st, err := g.opts.Breakers.LoadBreaker(ctx, g.cfg.Platform)
	if err != nil {
		return fmt.Errorf("load breaker: %w", err)
	}
	if st.Platform == "" {
		st = db.NewBreaker(g.cfg.Platform)
	}
	if st.RateFactor <= 0 {
		st.RateFactor = 1
	}
	g.st = st
	// Resume the backoff where the persisted failure streak left it.
	for range st.ConsecutiveFailures {
		g.bo.NextBackOff()
	}
	g.loaded = true
	g.applyFactorLocked(g.opts.Clock.Now())
	return nil
}

func (g *Gate) saveLocked(ctx context.Context) error {
	if err := g.opts.Breakers.SaveBreaker(ctx, g.st); err != nil {
		return err
	}
	if g.opts.OnChange != nil {
		g.opts.OnChange(g.st)
	}
	return nil
}

func (g *Gate) applyFactorLocked(now time.Time) {
	f := g.st.RateFactor
	if f <= 0 {
		f = 1
	}
	if f == g.factor {
		return
	}
	for _, b := range g.buckets {
		b.lim.SetLimitAt(now, b.base*rate.Limit(f))
	}
	g.factor = f
}

// admitLocked applies breaker and hold rules. It returns a wait to sleep
// before trying again, or an error.
func (g *Gate) admitLocked(ctx context.Context, now time.Time) (time.Duration, error) {
	st := &g.st
	changed := false
	switch st.State {
	case db.BreakerStopped:
		if st.PausedUntil != nil && now.Before(*st.PausedUntil) {
			return 0, g.blocked(KindBreaker, *st.PausedUntil, fmt.Sprintf("stopped for the day after %d breaker pauses", st.PausesToday))
		}
		st.State, st.ConsecutiveFailures, st.PausedUntil = db.BreakerClosed, 0, nil
		g.bo.Reset()
		changed = true
	case db.BreakerOpen:
		if st.PausedUntil != nil && now.Before(*st.PausedUntil) {
			return 0, g.blocked(KindBreaker, *st.PausedUntil, "breaker open: "+st.LastError)
		}
		st.State = db.BreakerHalfOpen
		changed = true
	}
	if st.RateFactor < 1 && st.RateFactorUntil != nil && !now.Before(*st.RateFactorUntil) {
		st.RateFactor, st.RateFactorUntil = 1, nil
		changed = true
	}
	var wait time.Duration
	if st.BlockedUntil != nil {
		if now.Before(*st.BlockedUntil) {
			wait = st.BlockedUntil.Sub(now)
			if g.cfg.MaxInlineWait > 0 && wait > g.cfg.MaxInlineWait {
				if changed {
					if err := g.saveLocked(ctx); err != nil {
						return 0, err
					}
				}
				return 0, g.blocked(KindRate, *st.BlockedUntil, "holding after "+st.LastError)
			}
		} else {
			st.BlockedUntil = nil
			changed = true
		}
	}
	if changed {
		if err := g.saveLocked(ctx); err != nil {
			return 0, err
		}
	}
	g.applyFactorLocked(now)
	return wait, nil
}

// reserveLocked picks the send time: spacing + jitter, then every bucket.
func (g *Gate) reserveLocked(now time.Time) (time.Time, error) {
	slot := now
	if g.cfg.MinInterval > 0 && !g.lastAt.IsZero() {
		interval := time.Duration(float64(g.cfg.MinInterval) / g.factor)
		jitter := time.Duration(float64(g.cfg.MaxJitter) * g.opts.Rand())
		if next := g.lastAt.Add(interval + jitter); next.After(slot) {
			slot = next
		}
	}
	var rs []*rate.Reservation
	for _, b := range g.buckets {
		r := b.lim.ReserveN(slot, 1)
		if !r.OK() {
			for _, x := range rs {
				x.CancelAt(now)
			}
			return time.Time{}, errors.New("rate limiter cannot admit a request")
		}
		rs = append(rs, r)
		if d := r.DelayFrom(slot); d > 0 {
			slot = slot.Add(d)
		}
	}
	if g.cfg.MaxInlineWait > 0 && slot.Sub(now) > g.cfg.MaxInlineWait {
		for _, r := range rs {
			r.CancelAt(now)
		}
		return time.Time{}, g.blocked(KindRate, slot, "rate limiter window full")
	}
	g.lastAt = slot
	return slot, nil
}

// Acquire waits until one request may be sent. It returns *BlockedError when
// the platform is paused, stopped, or the wait is too long to sleep inline.
func (g *Gate) Acquire(ctx context.Context) error {
	for range 50 {
		g.mu.Lock()
		if err := g.ensureLoadedLocked(ctx); err != nil {
			g.mu.Unlock()
			return err
		}
		now := g.opts.Clock.Now()
		wait, err := g.admitLocked(ctx, now)
		if err != nil {
			g.mu.Unlock()
			return err
		}
		if wait > 0 {
			g.mu.Unlock()
			if err := g.opts.Clock.Sleep(ctx, wait); err != nil {
				return err
			}
			continue
		}
		slot, err := g.reserveLocked(now)
		g.mu.Unlock()
		if err != nil {
			return err
		}
		return g.opts.Clock.Sleep(ctx, slot.Sub(now))
	}
	return errors.New("acquire: gave up after repeated holds")
}

// Success records a successful response: the failure streak and backoff
// reset and a half-open breaker closes.
func (g *Gate) Success(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ensureLoadedLocked(ctx); err != nil {
		return err
	}
	g.bo.Reset()
	if g.st.ConsecutiveFailures == 0 && g.st.State == db.BreakerClosed {
		return nil
	}
	g.st.ConsecutiveFailures = 0
	g.st.State = db.BreakerClosed
	g.st.PausedUntil = nil
	return g.saveLocked(ctx)
}

// Failure records a failed request (403, 5xx, network error). When the
// failure streak reaches FailuresBeforePause (or a half-open trial fails) the
// breaker opens and a *BlockedError is returned. Otherwise the next backoff
// step (at least retryAfter) becomes a platform-wide hold and nil is
// returned: the caller just calls Acquire again, which waits it out.
func (g *Gate) Failure(ctx context.Context, reason string, retryAfter time.Duration) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ensureLoadedLocked(ctx); err != nil {
		return err
	}
	now := g.opts.Clock.Now()
	st := &g.st
	st.ConsecutiveFailures++
	st.LastError = truncate(reason, 300)
	if st.State == db.BreakerHalfOpen || (g.cfg.FailuresBeforePause > 0 && st.ConsecutiveFailures >= g.cfg.FailuresBeforePause) {
		blk := g.openLocked(now)
		if err := g.saveLocked(ctx); err != nil {
			return err
		}
		g.opts.Log.Warn("breaker opened", "platform", g.cfg.Platform, "state", st.State,
			"until", blk.Until, "failures", st.ConsecutiveFailures, "pauses_today", st.PausesToday, "reason", st.LastError)
		return blk
	}
	d := g.bo.NextBackOff()
	if d == backoff.Stop {
		d = 0
	}
	d = max(d, retryAfter)
	if d > 0 {
		until := now.Add(d)
		if st.BlockedUntil == nil || until.After(*st.BlockedUntil) {
			st.BlockedUntil = &until
		}
	}
	g.opts.Log.Info("request failed; backing off", "platform", g.cfg.Platform, "backoff", d,
		"failures", st.ConsecutiveFailures, "reason", st.LastError)
	return g.saveLocked(ctx)
}

func (g *Gate) openLocked(now time.Time) *BlockedError {
	st := &g.st
	day := DayOf(now, g.cfg.Location)
	if st.PausesDay == nil || !st.PausesDay.Equal(day) {
		st.PausesDay = &day
		st.PausesToday = 0
	}
	st.PausesToday++
	if g.cfg.PausesBeforeStop > 0 && st.PausesToday >= g.cfg.PausesBeforeStop {
		until := NextMidnight(now, g.cfg.Location)
		st.State, st.PausedUntil = db.BreakerStopped, &until
		return g.blocked(KindBreaker, until, fmt.Sprintf("stopped until tomorrow: %d breaker pauses today (last error: %s)", st.PausesToday, st.LastError))
	}
	until := now.Add(g.cfg.PauseFor)
	st.State, st.PausedUntil = db.BreakerOpen, &until
	return g.blocked(KindBreaker, until, fmt.Sprintf("breaker open for %s after %d failures in a row (last error: %s)", g.cfg.PauseFor, st.ConsecutiveFailures, st.LastError))
}

// RateLimited records a 429. The platform holds until reset plus a random
// ResetExtraMin..ResetExtraMax, then runs at PenaltyFactor of its rate for
// PenaltyFor (the factor does not compound; a new 429 extends the window).
// known=false means the response had no reset header (DefaultReset is used).
func (g *Gate) RateLimited(ctx context.Context, reset time.Duration, known bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ensureLoadedLocked(ctx); err != nil {
		return err
	}
	now := g.opts.Clock.Now()
	if !known || reset < 0 {
		reset = g.cfg.DefaultReset
	}
	extra := g.cfg.ResetExtraMin
	if span := g.cfg.ResetExtraMax - g.cfg.ResetExtraMin; span > 0 {
		extra += time.Duration(float64(span) * g.opts.Rand())
	}
	st := &g.st
	until := now.Add(reset + extra)
	if st.BlockedUntil == nil || until.After(*st.BlockedUntil) {
		st.BlockedUntil = &until
	}
	if g.cfg.PenaltyFactor > 0 && g.cfg.PenaltyFactor < 1 && g.cfg.PenaltyFor > 0 {
		pu := now.Add(g.cfg.PenaltyFor)
		st.RateFactor, st.RateFactorUntil = g.cfg.PenaltyFactor, &pu
	}
	st.LastError = fmt.Sprintf("429 rate limited (reset %s)", reset)
	g.applyFactorLocked(now)
	g.opts.Log.Warn("rate limited", "platform", g.cfg.Platform, "hold_until", until, "rate_factor", st.RateFactor,
		"rate_factor_until", st.RateFactorUntil)
	return g.saveLocked(ctx)
}

// Block holds the platform until `until` (for example a provider quota that
// resets at a known time) and returns the matching *BlockedError.
func (g *Gate) Block(ctx context.Context, kind string, until time.Time, reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ensureLoadedLocked(ctx); err != nil {
		return err
	}
	if g.st.BlockedUntil == nil || until.After(*g.st.BlockedUntil) {
		g.st.BlockedUntil = &until
	}
	g.st.LastError = truncate(reason, 300)
	if err := g.saveLocked(ctx); err != nil {
		return err
	}
	return g.blocked(kind, until, reason)
}

// Spend adds n to today's (local day) metric, refusing past limit
// (limit <= 0: count only). Over the cap it returns *BlockedError until the
// next local midnight.
func (g *Gate) Spend(ctx context.Context, metric string, n, limit int64) error {
	now := g.opts.Clock.Now()
	_, err := g.opts.Quota.AddQuota(ctx, DayOf(now, g.cfg.Location), g.cfg.Platform, metric, n, limit)
	if errors.Is(err, db.ErrQuotaExceeded) {
		return g.blocked(KindQuota, NextMidnight(now, g.cfg.Location), fmt.Sprintf("daily %s cap of %d reached", metric, limit))
	}
	return err
}

// SpendHourly adds n to this local clock hour's metric (db.HourMetric),
// refusing past limit until the next hour.
func (g *Gate) SpendHourly(ctx context.Context, n, limit int64) error {
	now := g.opts.Clock.Now()
	metric := db.HourMetric(now.In(g.cfg.Location).Hour())
	_, err := g.opts.Quota.AddQuota(ctx, DayOf(now, g.cfg.Location), g.cfg.Platform, metric, n, limit)
	if errors.Is(err, db.ErrQuotaExceeded) {
		return g.blocked(KindQuota, NextHour(now, g.cfg.Location), fmt.Sprintf("hourly call cap of %d reached", limit))
	}
	return err
}

// Used returns today's usage of a metric.
func (g *Gate) Used(ctx context.Context, metric string) (int64, error) {
	return g.opts.Quota.GetQuota(ctx, DayOf(g.opts.Clock.Now(), g.cfg.Location), g.cfg.Platform, metric)
}

// Breaker returns a copy of the current breaker state.
func (g *Gate) Breaker(ctx context.Context) (db.Breaker, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ensureLoadedLocked(ctx); err != nil {
		return db.Breaker{}, err
	}
	return g.st, nil
}

// Factor returns the current rate factor (1 = full rate).
func (g *Gate) Factor() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.factor
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
