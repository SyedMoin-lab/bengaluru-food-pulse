package match_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/match"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/pipeline"
	"food-pulse/api/internal/testdb"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	g    *geo.Gazetteer
	cfg  config.Confidence
	n    int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := testdb.New(t, true)
	ctx := context.Background()
	g, err := geo.Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, ctx: ctx, pool: pool, g: g, cfg: config.Default().Confidence}
}

func (e *env) region(name string) int64 {
	e.t.Helper()
	for _, id := range e.g.Lookup(name) {
		if r, _ := e.g.Region(id); r.Name == name {
			return id
		}
	}
	e.t.Fatalf("no region %q", name)
	return 0
}

func (e *env) restaurant(name, region, status string, aliases ...string) int64 {
	e.t.Helper()
	var reg *int64
	if region != "" {
		id := e.region(region)
		reg = &id
	}
	if aliases == nil {
		aliases = []string{}
	}
	var id int64
	if err := e.pool.QueryRow(e.ctx, `
		INSERT INTO restaurants (name, name_norm, region_id, status, aliases) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		name, match.NormalizeName(name), reg, status, aliases).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) item(body string) int64 {
	e.t.Helper()
	e.n++
	r, err := db.UpsertItem(e.ctx, e.pool, db.ItemUpsert{Platform: "reddit", ExternalID: fmt.Sprintf("t1_m%d", e.n),
		Kind: "comment", BodyRaw: body, BodyFormat: model.FormatMarkdown, RawHash: model.RawHash("", body)})
	if err != nil {
		e.t.Fatal(err)
	}
	return r.ID
}

func (e *env) tx(fn func(pgx.Tx) error) {
	e.t.Helper()
	if err := db.InTx(e.ctx, e.pool, fn); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) resolve(rv *match.Resolver, in match.ResolveInput) match.Resolution {
	e.t.Helper()
	var res match.Resolution
	e.tx(func(tx pgx.Tx) error {
		var err error
		res, err = rv.Resolve(e.ctx, tx, in)
		return err
	})
	return res
}

func TestResolverMatchesAndCreatesCandidatesIdempotently(t *testing.T) {
	e := newEnv(t)
	meghana := e.restaurant("Meghana Foods", "Koramangala", "approved")
	paradiseHyd := e.restaurant("Paradise Biryani", "Hyderabad", "approved")
	junk := e.restaurant("Junk Place", "Bengaluru", "rejected")
	rv := &match.Resolver{Cfg: e.cfg, Gaz: e.g}
	blr, hyd := e.region("Bengaluru"), e.region("Hyderabad")

	r := e.resolve(rv, match.ResolveInput{Name: "Meghana's", RegionID: blr})
	if r.Restaurant.ID != meghana || r.Created || r.Similarity != 1 {
		t.Fatalf("Meghana's -> %+v", r)
	}
	r = e.resolve(rv, match.ResolveInput{Name: "Meghana Foods, Koramangala"})
	if r.Restaurant.ID != meghana {
		t.Fatalf("place suffix not stripped: %+v", r)
	}
	r = e.resolve(rv, match.ResolveInput{Name: "Meghna Foods", RegionID: blr})
	if r.Restaurant.ID != meghana || r.Similarity >= 1 || r.Similarity < e.cfg.MinTrigramSimilarity {
		t.Fatalf("misspelling not matched fuzzily: %+v", r)
	}

	// Region-aware: the only "Paradise" is in Hyderabad.
	if r = e.resolve(rv, match.ResolveInput{Name: "Paradise", RegionID: hyd}); r.Restaurant.ID != paradiseHyd {
		t.Fatalf("Paradise in Hyderabad -> %+v", r)
	}
	first := e.resolve(rv, match.ResolveInput{Name: "Paradise", RegionID: blr, Category: "Restaurant"})
	if !first.Created || first.Restaurant.ID == paradiseHyd || first.Restaurant.Status != "candidate" ||
		first.Similarity != match.NeutralSimilarity || first.Restaurant.RegionID != blr {
		t.Fatalf("Paradise in Bengaluru should create a candidate there: %+v", first)
	}
	second := e.resolve(rv, match.ResolveInput{Name: "PARADISE", RegionID: blr})
	if second.Created || second.Restaurant.ID != first.Restaurant.ID {
		t.Fatalf("second resolve created again: %+v", second)
	}

	// Unknown region: created with region NULL, idempotent too (NULLS NOT DISTINCT).
	a := e.resolve(rv, match.ResolveInput{Name: "Truffles, Indiranagar"})
	b := e.resolve(rv, match.ResolveInput{Name: "truffles"})
	if !a.Created || b.Created || a.Restaurant.ID != b.Restaurant.ID || a.Restaurant.Name != "Truffles" {
		t.Fatalf("truffles: %+v / %+v", a, b)
	}

	r = e.resolve(rv, match.ResolveInput{Name: "Junk Place", RegionID: blr})
	if r.Restaurant.ID != junk || !r.Rejected || r.Created {
		t.Fatalf("rejected restaurant: %+v", r)
	}
	e.tx(func(tx pgx.Tx) error {
		if _, err := rv.Resolve(e.ctx, tx, match.ResolveInput{Name: "!!!"}); err != match.ErrEmptyName {
			t.Errorf("empty name: %v", err)
		}
		return nil
	})

	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM restaurants`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("restaurants = %d (%v), want 3 seeded + 2 candidates", n, err)
	}
}

func TestResolverConcurrentCreateYieldsOneRow(t *testing.T) {
	e := newEnv(t)
	rv := &match.Resolver{Cfg: e.cfg, Gaz: e.g}
	blr := e.region("Bengaluru")
	ids := make(chan int64, 8)
	errs := make(chan error, 8)
	for range 8 {
		go func() {
			err := db.InTx(e.ctx, e.pool, func(tx pgx.Tx) error {
				r, err := rv.Resolve(e.ctx, tx, match.ResolveInput{Name: "Brahmin's Coffee Bar", RegionID: blr})
				ids <- r.Restaurant.ID
				return err
			})
			errs <- err
		}()
	}
	seen := map[int64]bool{}
	for range 8 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		seen[<-ids] = true
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM restaurants WHERE name_norm = 'brahmin coffee'`).Scan(&n); err != nil || n != 1 || len(seen) != 1 {
		t.Fatalf("rows = %d, distinct ids = %d (%v)", n, len(seen), err)
	}
}

type snap struct {
	conf      float64
	method    string
	status    string
	updated   time.Time
	restConf  float64
	restCount int
	restState string
	restUpd   time.Time
}

func (e *env) snapshot(restaurant, item int64) snap {
	e.t.Helper()
	var s snap
	if err := e.pool.QueryRow(e.ctx, `
		SELECT m.confidence::float8, m.method, m.review_status, m.updated_at,
		       r.confidence::float8, r.source_count, r.status, r.updated_at
		FROM mentions m JOIN restaurants r ON r.id = m.restaurant_id
		WHERE m.restaurant_id = $1 AND m.item_id = $2`, restaurant, item).
		Scan(&s.conf, &s.method, &s.status, &s.updated, &s.restConf, &s.restCount, &s.restState, &s.restUpd); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) upsert(in match.MentionInput) match.MentionResult {
	e.t.Helper()
	var res match.MentionResult
	e.tx(func(tx pgx.Tx) error {
		var err error
		res, err = match.UpsertMention(e.ctx, tx, e.cfg, e.g, in)
		return err
	})
	return res
}

func TestUpsertMention(t *testing.T) {
	e := newEnv(t)
	kor := e.region("Koramangala")
	rest := e.restaurant("Truffles", "Koramangala", "candidate")
	item := e.item("Truffles burgers are great")
	base := match.MentionInput{RestaurantID: rest, ItemID: item, ItemRegionID: kor, ItemRegionStrength: 0.955}

	// 1. A local-model mention with neutral similarity: review, still a candidate.
	in := base
	in.Method, in.Model, in.PromptSHA256, in.Similarity, in.Dishes = match.MethodOllama, "qwen", "p1", 0.5, []string{"burger"}
	r1 := e.upsert(in)
	s1 := e.snapshot(rest, item)
	if !r1.Changed || s1.status != match.StatusReview || s1.restState != "candidate" || s1.restCount != 1 {
		t.Fatalf("first upsert: %+v / %+v", r1, s1)
	}

	// 2. The same call again changes nothing, not even updated_at.
	r2 := e.upsert(in)
	if s2 := e.snapshot(rest, item); r2.Changed || s2 != s1 {
		t.Fatalf("repeat upsert changed the rows: %+v -> %+v", s1, s2)
	}

	// 3. A better mention (Claude, exact, and a second method agrees):
	// approved, and the candidate restaurant is promoted.
	in.Method, in.Model, in.PromptSHA256, in.Similarity, in.Dishes = match.MethodClaude, "claude", "p2", 1, []string{"fries"}
	r3 := e.upsert(in)
	s3 := e.snapshot(rest, item)
	if !r3.Evidence.Agreement || s3.status != match.StatusApproved || s3.method != match.MethodClaude ||
		s3.restState != "approved" || s3.conf <= s1.conf || r3.RestaurantStatus != "approved" {
		t.Fatalf("better upsert: %+v / %+v", r3, s3)
	}

	// 4. A weaker mention later never lowers confidence or status.
	in.Method, in.Similarity, in.Dishes = match.MethodTrigram, 0.5, nil
	r4 := e.upsert(in)
	s4 := e.snapshot(rest, item)
	if s4.conf != s3.conf || s4.status != match.StatusApproved || s4.method != match.MethodClaude || r4.StoredConfidence != r3.StoredConfidence {
		t.Fatalf("weaker upsert downgraded: %+v / %+v", r4, s4)
	}
	var dishes []string
	if err := e.pool.QueryRow(e.ctx, `SELECT dishes FROM mentions WHERE restaurant_id = $1`, rest).Scan(&dishes); err != nil ||
		fmt.Sprint(dishes) != "[burger fries]" {
		t.Fatalf("dishes = %v (%v)", dishes, err)
	}

	// 5. A reviewer rejects the mention: nothing un-rejects it.
	if _, err := e.pool.Exec(e.ctx, `UPDATE mentions SET review_status = 'rejected' WHERE restaurant_id = $1`, rest); err != nil {
		t.Fatal(err)
	}
	in.Method, in.Similarity = match.MethodManual, 1
	if r := e.upsert(in); r.ReviewStatus != match.StatusRejected {
		t.Fatalf("rejected mention changed to %s", r.ReviewStatus)
	}

	// 6. A rejected restaurant is never un-rejected; its new mentions start hidden.
	if _, err := e.pool.Exec(e.ctx, `UPDATE restaurants SET status = 'rejected' WHERE id = $1`, rest); err != nil {
		t.Fatal(err)
	}
	item2 := e.item("Truffles again")
	r6 := e.upsert(match.MentionInput{RestaurantID: rest, ItemID: item2, Method: match.MethodManual, Similarity: 1})
	if r6.ReviewStatus != match.StatusHidden || r6.RestaurantStatus != "rejected" {
		t.Fatalf("mention of a rejected restaurant: %+v", r6)
	}
}

func TestSourceCountCountsDuplicatesOnce(t *testing.T) {
	e := newEnv(t)
	rest := e.restaurant("Meghana Foods", "Bengaluru", "approved")
	a, b, c := e.item("Meghana is great"), e.item("Meghana is great!"), e.item("Meghana biryani")
	if _, err := e.pool.Exec(e.ctx, `UPDATE items SET duplicate_of = $1 WHERE id = $2`, a, b); err != nil {
		t.Fatal(err)
	}
	for _, it := range []struct{ id, root int64 }{{a, a}, {b, a}, {c, c}} {
		e.upsert(match.MentionInput{RestaurantID: rest, ItemID: it.id, ItemRootID: it.root, Method: match.MethodAlias, Similarity: 1})
	}
	var count int
	if err := e.pool.QueryRow(e.ctx, `SELECT source_count FROM restaurants WHERE id = $1`, rest).Scan(&count); err != nil || count != 2 {
		t.Fatalf("source_count = %d (%v), want 2 (a and its copy b count once)", count, err)
	}
	res := e.upsert(match.MentionInput{RestaurantID: rest, ItemID: c, Method: match.MethodAlias, Similarity: 1})
	if res.Evidence.SourceCount != 2 {
		t.Fatalf("evidence source count = %d, want 2", res.Evidence.SourceCount)
	}
}

func TestScanTrigramAndAgreement(t *testing.T) {
	e := newEnv(t)
	meghana := e.restaurant("Meghana Foods", "Koramangala", "approved")
	e.restaurant("Meghna Sweets", "Hyderabad", "candidate") // candidates are never scanned
	empire := e.restaurant("Hotel Empire", "Bengaluru", "approved")
	ix, err := match.LoadIndex(e.ctx, e.pool)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Len() != 2 {
		t.Fatalf("index has %d restaurants, want the 2 approved", ix.Len())
	}
	scan := func(text string) match.ScanResult {
		t.Helper()
		var res match.ScanResult
		e.tx(func(tx pgx.Tx) error {
			var err error
			res, err = match.Scan(e.ctx, tx, ix, e.g, match.ScanInput{Text: text, Tokens: pipeline.Tokenize(text),
				RegionID: e.region("Bengaluru"), MinSimilarity: e.cfg.MinTrigramSimilarity})
			return err
		})
		return res
	}

	res := scan("Had biryani at Meghna yesterday in Kormangala")
	if len(res.Alias) != 0 || len(res.Trigram) != 1 || res.Trigram[0].RestaurantID != meghana ||
		res.Trigram[0].Matched != "Meghna" || res.Trigram[0].Similarity < e.cfg.MinTrigramSimilarity {
		t.Fatalf("fuzzy scan = %+v", res)
	}
	t.Logf("similarity(meghna, meghana) = %v", res.Trigram[0].Similarity)

	res = scan("Meghana Foods is great. Later tried Meghna's biryani and Empire")
	if len(res.Merged) != 2 {
		t.Fatalf("merged = %+v", res.Merged)
	}
	m := res.Merged[0]
	if m.RestaurantID != meghana || m.Method != match.MethodAlias || !m.Agreement {
		t.Fatalf("alias + trigram on Meghana should agree: %+v", m)
	}
	if res.Merged[1].RestaurantID != empire || res.Merged[1].Method != match.MethodAlias {
		t.Fatalf("Empire: %+v", res.Merged[1])
	}

	if res = scan("Traffic was terrible near Silk Board today"); len(res.Merged) != 0 {
		t.Fatalf("unrelated text matched: %+v", res.Merged)
	}
}

func TestDeleteStaleRuleMentionsAndHighlights(t *testing.T) {
	e := newEnv(t)
	a := e.restaurant("Meghana Foods", "Bengaluru", "approved")
	b := e.restaurant("Hotel Empire", "Bengaluru", "approved")
	c := e.restaurant("Truffles", "Bengaluru", "approved")
	item := e.item("x")
	for _, m := range []struct {
		r              int64
		method, status string
	}{{a, "alias", "hidden"}, {b, "alias", "approved"}, {c, "claude", "review"}} {
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO mentions (restaurant_id, item_id, method, review_status, confidence)
			VALUES ($1, $2, $3, $4, 0.5)`, m.r, item, m.method, m.status); err != nil {
			t.Fatal(err)
		}
	}
	var gone []int64
	e.tx(func(tx pgx.Tx) error {
		var err error
		gone, err = match.DeleteStaleRuleMentions(e.ctx, tx, item, nil)
		return err
	})
	if fmt.Sprint(gone) != fmt.Sprint([]int64{a}) {
		t.Fatalf("deleted %v, want only the hidden rule mention of %d", gone, a)
	}

	md := "Loved **Hotel Empire** (the [Empire](https://example.com/empire) one) and Truffles’ ghee roast"
	if _, err := e.pool.Exec(e.ctx, `UPDATE items SET body_md = $2 WHERE id = $1`, item, md); err != nil {
		t.Fatal(err)
	}
	spans, err := match.ItemHighlights(e.ctx, e.pool, item)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range spans {
		got = append(got, s.Kind+":"+md[s.Start:s.End])
	}
	want := "[restaurant:Hotel Empire restaurant:Empire restaurant:Truffles dish:ghee roast]"
	if fmt.Sprint(got) != want {
		t.Fatalf("highlights = %v, want %s", got, want)
	}
}
