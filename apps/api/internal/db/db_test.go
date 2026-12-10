package db_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/testdb"
)

func TestSeedIsIdempotent(t *testing.T) {
	pool := testdb.New(t, false)
	ctx := context.Background()
	first, err := db.Seed(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if first.RegionsInserted != 18 || first.AliasesInserted != 7 || first.TargetsInserted != 5 || first.PricesUpserted != 1 {
		t.Fatalf("first seed = %+v", first)
	}
	second, err := db.Seed(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if second.RegionsInserted != 0 || second.AliasesInserted != 0 || second.TargetsInserted != 0 {
		t.Fatalf("second seed inserted rows: %+v", second)
	}
	if second.RegionsExisting != 18 || second.TargetsExisting != 5 {
		t.Fatalf("second seed = %+v", second)
	}

	// r/india maps to the country, r/bangalore to the city.
	var level string
	if err := pool.QueryRow(ctx, `SELECT r.level FROM targets t JOIN regions r ON r.id = t.region_id WHERE t.value = 'india'`).Scan(&level); err != nil || level != "country" {
		t.Fatalf("india target level = %q, %v", level, err)
	}
	if err := pool.QueryRow(ctx, `SELECT r.name FROM targets t JOIN regions r ON r.id = t.region_id WHERE t.value = 'bangalore'`).Scan(&level); err != nil || level != "Bengaluru" {
		t.Fatalf("bangalore target region = %q, %v", level, err)
	}
}

func TestUpsertItemVersionBumpsOnlyOnContentChange(t *testing.T) {
	pool := testdb.New(t, false)
	ctx := context.Background()
	in := db.ItemUpsert{
		Platform: "reddit", ExternalID: "t3_abc", Kind: "post", Title: "Best biryani in HSR?",
		BodyRaw: "Looking for recs", BodyFormat: "markdown", AuthorHash: "h1",
		Metrics: map[string]any{"score": 3},
	}
	in.RawHash = model.RawHash(in.Title, in.BodyRaw)

	r1, err := db.UpsertItem(ctx, pool, in)
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Inserted || !r1.Changed || r1.Version != 1 {
		t.Fatalf("first upsert = %+v", r1)
	}

	// The pipeline replaces links with what it extracted from the body.
	if _, err := pool.Exec(ctx, `UPDATE items SET links = '{https://example.com/menu}' WHERE id = $1`, r1.ID); err != nil {
		t.Fatal(err)
	}

	// Same content, new score: no version bump, metrics merged, and the
	// pipeline's links survive (no reprocess will follow).
	in.Metrics = map[string]any{"score": 40}
	in.Links = []string{"https://connector.example/other"}
	r2, err := db.UpsertItem(ctx, pool, in)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Inserted || r2.Changed || r2.Version != 1 || r2.ID != r1.ID {
		t.Fatalf("metrics-only upsert = %+v", r2)
	}
	var score int
	if err := pool.QueryRow(ctx, `SELECT (metrics->>'score')::int FROM items WHERE id = $1`, r1.ID).Scan(&score); err != nil || score != 40 {
		t.Fatalf("score = %d, %v", score, err)
	}
	var links []string
	if err := pool.QueryRow(ctx, `SELECT links FROM items WHERE id = $1`, r1.ID).Scan(&links); err != nil ||
		len(links) != 1 || links[0] != "https://example.com/menu" {
		t.Fatalf("links after unchanged re-see = %v, %v", links, err)
	}

	// Mark processed, then edit the body: version 2 and needs_processing again.
	if _, err := pool.Exec(ctx, `UPDATE items SET needs_processing = false, processed_version = 1 WHERE id = $1`, r1.ID); err != nil {
		t.Fatal(err)
	}
	in.BodyRaw = "Looking for recs. EDIT: tried Meghana, great"
	in.RawHash = model.RawHash(in.Title, in.BodyRaw)
	r3, err := db.UpsertItem(ctx, pool, in)
	if err != nil {
		t.Fatal(err)
	}
	if r3.Inserted || !r3.Changed || r3.Version != 2 {
		t.Fatalf("content-change upsert = %+v", r3)
	}
	var needs bool
	if err := pool.QueryRow(ctx, `SELECT needs_processing FROM items WHERE id = $1`, r1.ID).Scan(&needs); err != nil || !needs {
		t.Fatalf("needs_processing = %v, %v", needs, err)
	}
}

func TestItemSourcesAndSnapshotsDedupe(t *testing.T) {
	pool := testdb.New(t, false)
	ctx := context.Background()
	it, err := db.UpsertItem(ctx, pool, db.ItemUpsert{Platform: "reddit", ExternalID: "t3_x", Kind: "post", RawHash: model.RawHash("a", "b")})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"data":[]}`)
	s1, created1, err := db.SaveSnapshot(ctx, pool, db.Snapshot{SHA256: model.SHA256(raw), MIME: "application/json", Raw: raw, HTTPStatus: 200})
	if err != nil || !created1 {
		t.Fatalf("first snapshot: id=%d created=%v err=%v", s1, created1, err)
	}
	s2, created2, err := db.SaveSnapshot(ctx, pool, db.Snapshot{SHA256: model.SHA256(raw), MIME: "application/json", Raw: raw, HTTPStatus: 200})
	if err != nil || created2 || s2 != s1 {
		t.Fatalf("second snapshot: id=%d created=%v err=%v (want id %d)", s2, created2, err, s1)
	}

	q := "bangalore"
	src := db.ItemSource{ItemID: it.ID, SourceURL: "https://arctic-shift.photon-reddit.com/api/posts/search?subreddit=bangalore",
		DiscoveredVia: model.ViaRedditListing, Query: &q, SnapshotID: &s1}
	a, err := db.UpsertItemSource(ctx, pool, src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := db.UpsertItemSource(ctx, pool, src)
	if err != nil || a != b {
		t.Fatalf("same source path made a new row: %d vs %d, %v", a, b, err)
	}
	// A NULL query is still deduplicated (UNIQUE NULLS NOT DISTINCT).
	src.Query = nil
	c, _ := db.UpsertItemSource(ctx, pool, src)
	d, _ := db.UpsertItemSource(ctx, pool, src)
	if c != d || c == a {
		t.Fatalf("null-query source rows: %d %d (first %d)", c, d, a)
	}
	var seen int
	if err := pool.QueryRow(ctx, `SELECT seen_count FROM item_sources WHERE id = $1`, a).Scan(&seen); err != nil || seen != 2 {
		t.Fatalf("seen_count = %d, %v", seen, err)
	}
}

func TestAddQuotaNeverExceedsCapUnderConcurrency(t *testing.T) {
	pool := testdb.New(t, false)
	ctx := context.Background()
	day := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	const limit = 50
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, refused := 0, 0
	for range 80 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.AddQuota(ctx, pool, day, "reddit", db.MetricRequests, 1, limit)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, db.ErrQuotaExceeded):
				refused++
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	used, err := db.GetQuota(ctx, pool, day, "reddit", db.MetricRequests)
	if err != nil {
		t.Fatal(err)
	}
	if ok != limit || refused != 30 || used != limit {
		t.Fatalf("ok=%d refused=%d used=%d, want 50/30/50", ok, refused, used)
	}
}

func TestCursorNeverMovesBackwards(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	var targetID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM targets WHERE value = 'bangalore'`).Scan(&targetID); err != nil {
		t.Fatal(err)
	}
	newer := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	older := newer.Add(-48 * time.Hour)
	save := func(ts time.Time, id string) {
		t.Helper()
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return db.SaveCursor(ctx, tx, model.Cursor{TargetID: targetID, WatermarkTS: &ts, WatermarkID: id}, nil)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	save(newer, "t3_new")
	save(older, "t3_old")
	c, err := db.GetCursor(ctx, pool, targetID)
	if err != nil {
		t.Fatal(err)
	}
	if c.WatermarkTS == nil || !c.WatermarkTS.Equal(newer) || c.WatermarkID != "t3_new" {
		t.Fatalf("cursor = %+v, want watermark %v t3_new", c, newer)
	}

	// A rolled-back transaction leaves the cursor untouched.
	later := newer.Add(time.Hour)
	_ = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := db.SaveCursor(ctx, tx, model.Cursor{TargetID: targetID, WatermarkTS: &later, WatermarkID: "t3_later"}, nil); err != nil {
			return err
		}
		return errors.New("upserts failed")
	})
	c, _ = db.GetCursor(ctx, pool, targetID)
	if c.WatermarkID != "t3_new" {
		t.Fatalf("cursor advanced despite rollback: %+v", c)
	}
}
