package geo_test

import (
	"context"
	"testing"
	"time"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/testdb"
)

func TestLoadAndCacheFromDatabase(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	g, err := geo.Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if g.Len() != 18 {
		t.Fatalf("gazetteer has %d regions, want 18 seeded", g.Len())
	}
	hits := g.Match("Kormangala, Bangalore")
	if len(hits) != 2 {
		t.Fatalf("hits = %+v", hits)
	}
	kor, _ := g.Region(hits[0].RegionIDs[0])
	if kor.Name != "Koramangala" || kor.Level != geo.LevelLocality || g.CityOf(kor.ID) != hits[1].RegionIDs[0] {
		t.Fatalf("Kormangala resolved to %+v", kor)
	}
	if id, _, ok := g.ResolvePincode("560034"); !ok || id != kor.ID {
		t.Fatalf("pincode 560034 -> %d", id)
	}

	c := geo.NewCache(pool, time.Hour)
	g1, err := c.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g2, _ := c.Get(ctx)
	if g1 != g2 {
		t.Error("cache reloaded before its TTL")
	}
	c.Invalidate()
	if g3, _ := c.Get(ctx); g3 == g1 {
		t.Error("Invalidate did not force a reload")
	}
}

func TestApplyLLMGuess(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	g, err := geo.Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	blr := g.Lookup("Bengaluru")[0]
	r, err := db.UpsertItem(ctx, pool, db.ItemUpsert{Platform: "reddit", ExternalID: "t3_geo", Kind: "post",
		Title: "where to eat", BodyRaw: "any tips", BodyFormat: model.FormatMarkdown, RawHash: model.RawHash("where to eat", "any tips")})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := db.SetItemRegion(ctx, pool, db.ItemRegion{ItemID: r.ID, Version: r.Version, RegionID: &blr,
		Method: geo.MethodTarget, Strength: 0.85}); err != nil || !ok {
		t.Fatalf("set region: %v %v", ok, err)
	}

	// Stale version: no change.
	if _, changed, err := geo.ApplyLLMGuess(ctx, pool, g, r.ID, r.Version+1, "Koramangala"); err != nil || changed {
		t.Fatalf("stale guess applied: %v %v", changed, err)
	}
	// Conflicting city: no change.
	if _, changed, err := geo.ApplyLLMGuess(ctx, pool, g, r.ID, r.Version, "Hyderabad"); err != nil || changed {
		t.Fatalf("conflicting guess applied: %v %v", changed, err)
	}
	// Unknown place: no change, nothing created.
	if _, changed, err := geo.ApplyLLMGuess(ctx, pool, g, r.ID, r.Version, "Mumbai"); err != nil || changed {
		t.Fatalf("unknown guess applied: %v %v", changed, err)
	}
	// Refining guess: Koramangala, target+llm, noisy-OR(0.85, 0.5).
	res, changed, err := geo.ApplyLLMGuess(ctx, pool, g, r.ID, r.Version, "Kormangala, Bangalore")
	if err != nil || !changed {
		t.Fatalf("refining guess: %v %v", changed, err)
	}
	cur, err := db.GetItemRegion(ctx, pool, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.RegionID == nil || *cur.RegionID != res.RegionID || cur.Method != "target+llm" || cur.Strength != 0.925 {
		t.Fatalf("stored region = %+v, want Koramangala/target+llm/0.925", cur)
	}
	// Same guess again (retried job): no change.
	if _, changed, err := geo.ApplyLLMGuess(ctx, pool, g, r.ID, r.Version, "Koramangala"); err != nil || changed {
		t.Fatalf("repeated guess changed the row: %v %v", changed, err)
	}
	var regions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM regions`).Scan(&regions); err != nil || regions != 18 {
		t.Fatalf("regions = %d (%v): guesses must never create regions", regions, err)
	}
	// Missing item: no error, no change.
	if _, changed, err := geo.ApplyLLMGuess(ctx, pool, g, 999999, 1, "Koramangala"); err != nil || changed {
		t.Fatalf("missing item: %v %v", changed, err)
	}
}
