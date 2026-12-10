package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/testdb"
)

// TestDBStoreBreakerAndStatus persists a breaker and quota through Postgres
// and reads them back through Status (GET /api/quotas).
func TestDBStoreBreakerAndStatus(t *testing.T) {
	pool := testdb.New(t, false)
	ctx := context.Background()
	cfg := config.Default()
	cfg.Env.YouTubeAPIKey = "k"
	clk := NewFakeClock(start)
	store := DBStore{Q: pool}
	gates := NewGates(cfg, GateOptions{Clock: clk, Quota: store, Breakers: store, Rand: fixed(0)})
	g := gates["reddit"]

	for range 3 {
		if err := g.Spend(ctx, db.MetricRequests, 1, int64(cfg.ArcticShift.DailyCap)); err != nil {
			t.Fatal(err)
		}
	}
	if err := gates["instagram"].SpendHourly(ctx, 1, 200); err != nil {
		t.Fatal(err)
	}
	if err := gates["youtube"].Spend(ctx, db.MetricUnits, 7, 10000); err != nil {
		t.Fatal(err)
	}
	var blk error
	for range 3 {
		blk = g.Failure(ctx, "HTTP 503", 0)
	}
	if !errors.Is(blk, ErrBlocked) {
		t.Fatalf("breaker did not open: %v", blk)
	}

	// A fresh gate (another process) loads the open breaker from Postgres.
	g2 := NewGate(ArcticShiftConfig(cfg), GateOptions{Clock: clk, Quota: store, Breakers: store})
	if err := g2.Acquire(ctx); !errors.Is(err, ErrBlocked) {
		t.Fatalf("persisted breaker not loaded: %v", err)
	}

	s, err := Status(ctx, pool, cfg, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if s.Day != "2026-12-09" || s.Hour != 10 {
		t.Fatalf("day/hour %s %d", s.Day, s.Hour)
	}
	if s.ArcticShift.RequestsToday != 3 || s.ArcticShift.RequestsLeft != 1997 {
		t.Fatalf("arctic %+v", s.ArcticShift)
	}
	if s.YouTube.UnitsUsed != 7 || s.YouTube.UnitsLeft != 9993 || s.YouTube.SearchCallsCap != 100 {
		t.Fatalf("youtube %+v", s.YouTube)
	}
	if s.Instagram.CallsThisHour != 1 || s.Instagram.CallsLeftThisHour != 199 {
		t.Fatalf("instagram %+v", s.Instagram)
	}
	if !s.Configured["reddit"] || !s.Configured["youtube"] || s.Configured["instagram"] {
		t.Fatalf("configured %v", s.Configured)
	}
	if len(s.Breakers) != 3 {
		t.Fatalf("breakers %d", len(s.Breakers))
	}
	rb := s.Breakers[0]
	if rb.Platform != "reddit" || rb.EffectiveState != db.BreakerOpen || !rb.Blocked || rb.PausesToday != 1 {
		t.Fatalf("reddit breaker %+v", rb)
	}
	// After the pause the status reports half_open.
	s2, err := Status(ctx, pool, cfg, clk.Now().Add(31*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if s2.Breakers[0].EffectiveState != db.BreakerHalfOpen || s2.Breakers[0].Blocked {
		t.Fatalf("after pause %+v", s2.Breakers[0])
	}
}
