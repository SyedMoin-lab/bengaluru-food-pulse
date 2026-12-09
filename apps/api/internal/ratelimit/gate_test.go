package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v5"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
)

var ist = config.Default().Location()

// 10:00 IST on Wednesday 9 Dec 2026.
var start = time.Date(2026, 12, 9, 10, 0, 0, 0, ist)

func fixed(v float64) func() float64 { return func() float64 { return v } }

// arcticGate returns the production Arctic Shift config with deterministic
// jitter (r) and backoff steps without jitter.
func arcticGate(t *testing.T, r float64) (*Gate, *FakeClock, *MemStore) {
	t.Helper()
	cfg := ArcticShiftConfig(config.Default())
	steps := []time.Duration{30 * time.Second, 2 * time.Minute, 8 * time.Minute}
	cfg.NewBackOff = func() backoff.BackOff { return &StepBackOff{Steps: steps} }
	clk := NewFakeClock(start)
	st := NewMemStore()
	return NewGate(cfg, GateOptions{Clock: clk, Quota: st, Breakers: st, Rand: fixed(r)}), clk, st
}

func mustAcquire(t *testing.T, g *Gate) {
	t.Helper()
	if err := g.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
}

func TestArcticShiftSpacingAndJitter(t *testing.T) {
	// Jitter draw 0.75: 3s + 2s*0.75 = 4.5s between requests (above the
	// 15/min bucket's 4s).
	g, clk, _ := arcticGate(t, 0.75)
	mustAcquire(t, g)
	if clk.Slept() != 0 {
		t.Fatalf("first request waited %v", clk.Slept())
	}
	mustAcquire(t, g)
	if got := clk.Sleeps()[0]; got != 4500*time.Millisecond {
		t.Fatalf("second request waited %v, want 4.5s", got)
	}
}

func TestArcticShiftPerMinuteCap(t *testing.T) {
	// No jitter: spacing alone would allow 20/min; the bucket keeps it at 15.
	g, clk, _ := arcticGate(t, 0)
	for range 16 {
		mustAcquire(t, g)
	}
	// 16 requests need at least 15 gaps of 4s = 60s: never 16 in a minute.
	if clk.Slept() < 60*time.Second {
		t.Fatalf("16 requests in %v; more than 15 per minute", clk.Slept())
	}
	for _, s := range clk.Sleeps() {
		if s < 3*time.Second {
			t.Fatalf("gap %v below the 3s minimum", s)
		}
	}
}

func TestRateLimited429HoldsThenHalvesRate(t *testing.T) {
	g, clk, st := arcticGate(t, 0)
	ctx := context.Background()
	mustAcquire(t, g)
	if err := g.RateLimited(ctx, 20*time.Second, true); err != nil {
		t.Fatal(err)
	}
	b, _ := st.LoadBreaker(ctx, "reddit")
	if b.BlockedUntil == nil || !b.BlockedUntil.Equal(start.Add(30*time.Second)) { // reset 20s + 10s extra (r=0)
		t.Fatalf("blocked_until %v", b.BlockedUntil)
	}
	if b.RateFactor != 0.5 || b.RateFactorUntil == nil || !b.RateFactorUntil.Equal(start.Add(time.Hour)) {
		t.Fatalf("rate factor %v until %v", b.RateFactor, b.RateFactorUntil)
	}
	mustAcquire(t, g) // waits out the hold inline (30s < 2m)
	if clk.Now().Before(start.Add(30 * time.Second)) {
		t.Fatalf("request sent at %v before the reset", clk.Now())
	}
	before := clk.Now()
	mustAcquire(t, g)
	if gap := clk.Now().Sub(before); gap < 6*time.Second { // 3s/0.5; bucket 7.5/min = 8s
		t.Fatalf("gap after 429 = %v, want half rate (>= 6s)", gap)
	}
	if g.Factor() != 0.5 {
		t.Fatalf("factor %v", g.Factor())
	}
	// A second 429 does not compound the factor.
	if err := g.RateLimited(ctx, 0, true); err != nil {
		t.Fatal(err)
	}
	if g.Factor() != 0.5 {
		t.Fatalf("factor compounded to %v", g.Factor())
	}
	// After the penalty window the rate returns to normal.
	clk.Advance(2 * time.Hour)
	mustAcquire(t, g)
	if g.Factor() != 1 {
		t.Fatalf("factor after penalty window = %v", g.Factor())
	}
}

func TestRateLimitedLongResetSnoozes(t *testing.T) {
	g, _, _ := arcticGate(t, 0.5)
	ctx := context.Background()
	if err := g.RateLimited(ctx, 10*time.Minute, true); err != nil {
		t.Fatal(err)
	}
	err := g.Acquire(ctx)
	be, ok := AsBlocked(err)
	if !ok || be.Kind != KindRate {
		t.Fatalf("want rate BlockedError, got %v", err)
	}
	if want := start.Add(10*time.Minute + 20*time.Second); !be.Until.Equal(want) { // 10 + 20s extra (r=0.5)
		t.Fatalf("until %v want %v", be.Until, want)
	}
	if !errors.Is(err, ErrBlocked) {
		t.Fatal("BlockedError must match ErrBlocked")
	}
}

func TestBreakerBackoffOpenHalfOpenAndStop(t *testing.T) {
	g, clk, st := arcticGate(t, 0)
	ctx := context.Background()

	// Failure 1 and 2: backoff holds of 30s and 2m, no error.
	mustAcquire(t, g)
	if err := g.Failure(ctx, "HTTP 503", 0); err != nil {
		t.Fatalf("failure 1: %v", err)
	}
	t1 := clk.Now()
	mustAcquire(t, g)
	if d := clk.Now().Sub(t1); d != 30*time.Second {
		t.Fatalf("backoff after failure 1 = %v, want 30s", d)
	}
	if err := g.Failure(ctx, "HTTP 403", 0); err != nil {
		t.Fatalf("failure 2: %v", err)
	}
	t2 := clk.Now()
	mustAcquire(t, g)
	if d := clk.Now().Sub(t2); d != 2*time.Minute {
		t.Fatalf("backoff after failure 2 = %v, want 2m", d)
	}

	// Failure 3 opens the breaker for 30 minutes.
	err := g.Failure(ctx, "HTTP 502", 0)
	be, ok := AsBlocked(err)
	if !ok || be.Kind != KindBreaker || !be.Until.Equal(clk.Now().Add(30*time.Minute)) {
		t.Fatalf("failure 3: %v", err)
	}
	if b, _ := st.LoadBreaker(ctx, "reddit"); b.State != db.BreakerOpen || b.PausesToday != 1 {
		t.Fatalf("persisted breaker %+v", b)
	}
	if err := g.Acquire(ctx); !errors.Is(err, ErrBlocked) {
		t.Fatalf("acquire while open: %v", err)
	}

	// A gate built on the same store (another worker / restart) sees it too.
	g2 := NewGate(g.Config(), GateOptions{Clock: clk, Quota: st, Breakers: st, Rand: fixed(0)})
	if err := g2.Acquire(ctx); !errors.Is(err, ErrBlocked) {
		t.Fatalf("persisted breaker not honoured: %v", err)
	}

	// After the pause: half-open trial; success closes.
	clk.Advance(31 * time.Minute)
	mustAcquire(t, g)
	if b, _ := g.Breaker(ctx); b.State != db.BreakerHalfOpen {
		t.Fatalf("state after pause = %s", b.State)
	}
	if err := g.Success(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := g.Breaker(ctx); b.State != db.BreakerClosed || b.ConsecutiveFailures != 0 {
		t.Fatalf("after success %+v", b)
	}

	// Half-open trial failure re-opens immediately (pause 2).
	for range 3 {
		mustAcquire(t, g)
		_ = g.Failure(ctx, "HTTP 500", 0)
	}
	clk.Advance(31 * time.Minute)
	mustAcquire(t, g)
	err = g.Failure(ctx, "HTTP 500", 0)
	be, ok = AsBlocked(err)
	if !ok || be.Kind != KindBreaker {
		t.Fatalf("half-open failure: %v", err)
	}
	b, _ := g.Breaker(ctx)
	if b.PausesToday != 3 || b.State != db.BreakerStopped {
		// pause 2 came from the third failure in a row; the half-open failure is pause 3
		t.Fatalf("after third pause %+v", b)
	}
	if want := time.Date(2026, 12, 10, 0, 0, 0, 0, ist); !be.Until.Equal(want) {
		t.Fatalf("stopped until %v, want next IST midnight %v", be.Until, want)
	}
	if err := g.Acquire(ctx); !errors.Is(err, ErrBlocked) {
		t.Fatalf("acquire while stopped: %v", err)
	}
	// Next IST day: running again with a fresh count.
	clk.Advance(time.Date(2026, 12, 10, 0, 1, 0, 0, ist).Sub(clk.Now()))
	mustAcquire(t, g)
	if b, _ := g.Breaker(ctx); b.State != db.BreakerClosed {
		t.Fatalf("state next day = %s", b.State)
	}
}

func TestDailyCap(t *testing.T) {
	g, clk, st := arcticGate(t, 0)
	ctx := context.Background()
	for i := range 3 {
		if err := g.Spend(ctx, db.MetricRequests, 1, 3); err != nil {
			t.Fatalf("spend %d: %v", i, err)
		}
	}
	err := g.Spend(ctx, db.MetricRequests, 1, 3)
	be, ok := AsBlocked(err)
	if !ok || be.Kind != KindQuota {
		t.Fatalf("over cap: %v", err)
	}
	if want := time.Date(2026, 12, 10, 0, 0, 0, 0, ist); !be.Until.Equal(want) {
		t.Fatalf("until %v want %v", be.Until, want)
	}
	if used, _ := g.Used(ctx, db.MetricRequests); used != 3 {
		t.Fatalf("used %d (a refused spend must not count)", used)
	}
	// 23:59 IST is still the same day; 00:00 IST is a new day.
	clk.Advance(time.Date(2026, 12, 9, 23, 59, 0, 0, ist).Sub(clk.Now()))
	if err := g.Spend(ctx, db.MetricRequests, 1, 3); !errors.Is(err, ErrBlocked) {
		t.Fatalf("23:59 IST: %v", err)
	}
	clk.Advance(time.Minute)
	if err := g.Spend(ctx, db.MetricRequests, 1, 3); err != nil {
		t.Fatalf("new IST day: %v", err)
	}
	if v, _ := st.GetQuota(ctx, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), "reddit", db.MetricRequests); v != 1 {
		t.Fatalf("new day usage %d", v)
	}
}

func TestHourlyCap(t *testing.T) {
	cfg := InstagramConfig(config.Default())
	clk := NewFakeClock(time.Date(2026, 12, 9, 10, 15, 0, 0, ist))
	g := NewGate(cfg, GateOptions{Clock: clk})
	ctx := context.Background()
	for range 2 {
		if err := g.SpendHourly(ctx, 1, 2); err != nil {
			t.Fatal(err)
		}
	}
	err := g.SpendHourly(ctx, 1, 2)
	be, ok := AsBlocked(err)
	if !ok || be.Kind != KindQuota || !be.Until.Equal(time.Date(2026, 12, 9, 11, 0, 0, 0, ist)) {
		t.Fatalf("hourly cap: %v", err)
	}
	if used, _ := g.Used(ctx, db.HourMetric(10)); used != 2 {
		t.Fatalf("calls_h10 = %d", used)
	}
	clk.Advance(45 * time.Minute)
	if err := g.SpendHourly(ctx, 1, 2); err != nil {
		t.Fatalf("next hour: %v", err)
	}
}

func TestInstagramHourlyBucket(t *testing.T) {
	cfg := InstagramConfig(config.Default()) // 200/hour, burst 1 -> one every 18s
	clk := NewFakeClock(start)
	g := NewGate(cfg, GateOptions{Clock: clk})
	for range 3 {
		mustAcquire(t, g)
	}
	if s := clk.Slept(); s < 36*time.Second || s > 36*time.Second+time.Millisecond {
		t.Fatalf("3 calls took %v, want 36s", clk.Slept())
	}
}

func TestBlockProviderQuota(t *testing.T) {
	g := NewGate(InstagramConfig(config.Default()), GateOptions{Clock: NewFakeClock(start)})
	until := start.Add(5 * time.Hour)
	err := g.Block(context.Background(), KindQuota, until, "quotaExceeded")
	if be, ok := AsBlocked(err); !ok || !be.Until.Equal(until) {
		t.Fatalf("block: %v", err)
	}
	if err := g.Acquire(context.Background()); !errors.Is(err, ErrBlocked) {
		t.Fatalf("acquire after block: %v", err)
	}
}

func TestOnChangeCalled(t *testing.T) {
	var got []db.Breaker
	cfg := ArcticShiftConfig(config.Default())
	g := NewGate(cfg, GateOptions{Clock: NewFakeClock(start), OnChange: func(b db.Breaker) { got = append(got, b) }})
	_ = g.Failure(context.Background(), "x", 0)
	if len(got) != 1 || got[0].ConsecutiveFailures != 1 || got[0].Platform != string(model.Reddit) {
		t.Fatalf("OnChange %+v", got)
	}
}

func TestStepBackOff(t *testing.T) {
	b := &StepBackOff{Steps: []time.Duration{time.Second, 2 * time.Second}, Jitter: 0.5, Rand: fixed(1)}
	if d := b.NextBackOff(); d != 1500*time.Millisecond {
		t.Fatalf("step 1 %v", d)
	}
	if d := b.NextBackOff(); d != 3*time.Second {
		t.Fatalf("step 2 %v", d)
	}
	if d := b.NextBackOff(); d != 3*time.Second {
		t.Fatalf("step 3 repeats last: %v", d)
	}
	b.Reset()
	if d := b.NextBackOff(); d != 1500*time.Millisecond {
		t.Fatalf("after reset %v", d)
	}
}

func TestBlockedErrorWait(t *testing.T) {
	e := &BlockedError{Until: start.Add(-time.Minute)}
	if e.Wait(start) != time.Second {
		t.Fatal("past until must snooze at least 1s")
	}
	if NextHour(time.Date(2026, 12, 9, 23, 30, 0, 0, ist), ist) != time.Date(2026, 12, 10, 0, 0, 0, 0, ist) {
		t.Fatal("NextHour across midnight")
	}
	if d := DayOf(time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC), ist); d != time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("DayOf 20:00 UTC = 01:30 IST next day, got %v", d)
	}
}
