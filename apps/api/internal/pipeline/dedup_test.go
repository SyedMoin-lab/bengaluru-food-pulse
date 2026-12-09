package pipeline_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/pipeline"
	"bengaluru-food-pulse/api/internal/testdb"
)

type dedupEnv struct {
	t    *testing.T
	pool *pgxpool.Pool
	cfg  config.Dedup
	n    int
}

// insert stores a raw item the way the fetch side does and returns its id.
func (e *dedupEnv) insert(title, body string) int64 {
	e.t.Helper()
	e.n++
	r, err := db.UpsertItem(context.Background(), e.pool, db.ItemUpsert{
		Platform: "reddit", ExternalID: fmt.Sprintf("t1_%d", e.n), Kind: "comment",
		Title: title, BodyRaw: body, BodyFormat: model.FormatMarkdown, RawHash: model.RawHash(title, body),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return r.ID
}

// process runs the dedup part of the process job for one item.
func (e *dedupEnv) process(id int64) pipeline.DedupResult {
	e.t.Helper()
	ctx := context.Background()
	var title, body string
	var version int
	if err := e.pool.QueryRow(ctx, `SELECT COALESCE(title, ''), body_raw, version FROM items WHERE id = $1`, id).
		Scan(&title, &body, &version); err != nil {
		e.t.Fatal(err)
	}
	out, err := pipeline.Run(pipeline.Input{Title: title, BodyRaw: body, BodyFormat: model.FormatMarkdown})
	if err != nil {
		e.t.Fatal(err)
	}
	var res pipeline.DedupResult
	err = db.InTx(ctx, e.pool, func(tx pgx.Tx) error {
		if err := db.LockProcessWrites(ctx, tx); err != nil {
			return err
		}
		res, err = pipeline.FindDuplicates(ctx, tx, e.cfg, id, out.Title, out)
		if err != nil {
			return err
		}
		var sh *int64
		if out.HasSimhash() {
			v := int64(out.Simhash)
			sh = &v
		}
		if _, err := pipeline.ApplyDedup(ctx, tx, id, res); err != nil {
			return err
		}
		ok, err := db.SaveProcessedItem(ctx, tx, db.ProcessedItem{
			ID: id, Version: version, BodyMD: out.BodyMD, BodyText: out.BodyText,
			ContentHash: out.ContentHash, Simhash: sh, WordCount: out.WordCount, DuplicateOf: res.DuplicateOf,
		}, true)
		if err != nil || !ok {
			return fmt.Errorf("save: ok=%v err=%w", ok, err)
		}
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *dedupEnv) dupOf(id int64) int64 {
	e.t.Helper()
	var d *int64
	if err := e.pool.QueryRow(context.Background(), `SELECT duplicate_of FROM items WHERE id = $1`, id).Scan(&d); err != nil {
		e.t.Fatal(err)
	}
	if d == nil {
		return 0
	}
	return *d
}

func newDedupEnv(t *testing.T) *dedupEnv {
	return &dedupEnv{t: t, pool: testdb.New(t, false), cfg: config.Default().Dedup}
}

const longReview = `Went to Meghana Foods in Koramangala last weekend with a few friends from work.
The chicken boneless biryani was as good as people say, the rice was fragrant and not oily,
and the portion easily feeds two. We also ordered the paneer biryani for the vegetarians in the
group and they were happy with it. Service was quick even though the place was packed and there
was a twenty minute wait at the door. Prices have gone up a bit since last year but it is still
reasonable for the quantity. Parking on the main road is a nightmare so take an auto if you can.
Would definitely go back for the biryani, skip the starters next time.`

const otherLong = `Spent a Saturday morning walking around VV Puram food street with my cousins. We started
with holige and obbattu from the stall near the temple, moved on to masala dosa that was crisp and buttery,
and finished with gulkand ice cream that everyone loved. The street gets very crowded after six in the
evening, so going early is the move if you want to actually sit down and eat without being pushed around.
Most stalls take UPI now. Bring water and wear comfortable shoes because you will walk a lot. The congress
kadlekai was the surprise of the day and I would go back just for that and the fresh sugarcane juice.`

func TestFindDuplicatesLongTexts(t *testing.T) {
	e := newDedupEnv(t)
	a := e.insert("Meghana review", longReview)
	b := e.insert("Meghana review", strings.Replace(longReview, "fragrant", "aromatic", 1))
	c := e.insert("VV Puram", otherLong)
	d := e.insert("MEGHANA REVIEW", strings.ToUpper(longReview)+"!!!") // same folded text: exact hash

	if r := e.process(a); r.DuplicateOf != nil || r.Method != "simhash" {
		t.Fatalf("original: %+v", r)
	}
	if r := e.process(b); r.DuplicateOf == nil || *r.DuplicateOf != a {
		t.Fatalf("one-word edit not marked duplicate of %d: %+v", a, r)
	}
	if r := e.process(c); r.DuplicateOf != nil {
		t.Fatalf("unrelated text marked duplicate: %+v", r)
	}
	if r := e.process(d); r.DuplicateOf == nil || *r.DuplicateOf != a {
		t.Fatalf("reformatted copy not marked duplicate of %d: %+v", a, r)
	}

	// Idempotent: processing again changes nothing.
	for _, id := range []int64{a, b, c, d} {
		e.process(id)
	}
	if e.dupOf(a) != 0 || e.dupOf(b) != a || e.dupOf(c) != 0 || e.dupOf(d) != a {
		t.Fatalf("after rerun: a=%d b=%d c=%d d=%d", e.dupOf(a), e.dupOf(b), e.dupOf(c), e.dupOf(d))
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM items`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("items = %d (%v); duplicates must never be deleted", n, err)
	}
}

func TestFindDuplicatesLaterCopyProcessedFirst(t *testing.T) {
	e := newDedupEnv(t)
	orig := e.insert("Meghana review", longReview)
	copy1 := e.insert("Meghana review", strings.Replace(longReview, "quick", "fast", 1))
	// The copy is processed before the original (two workers, any order).
	if r := e.process(copy1); r.DuplicateOf != nil {
		t.Fatalf("copy has nothing to point at yet: %+v", r)
	}
	r := e.process(orig)
	if r.DuplicateOf != nil || len(r.Repoint) != 1 || r.Repoint[0] != copy1 {
		t.Fatalf("original: %+v", r)
	}
	if got := e.dupOf(copy1); got != orig {
		t.Fatalf("copy duplicate_of = %d, want earliest item %d", got, orig)
	}
}

func TestFindDuplicatesClearsStaleMarksWhenOriginalChanges(t *testing.T) {
	e := newDedupEnv(t)
	a := e.insert("Meghana review", longReview)
	b := e.insert("Meghana review", strings.Replace(longReview, "fragrant", "aromatic", 1))
	e.process(a)
	e.process(b)
	if e.dupOf(b) != a {
		t.Fatal("setup: b should duplicate a")
	}
	// The author rewrites a completely: b is no longer its duplicate.
	if _, err := db.UpsertItem(context.Background(), e.pool, db.ItemUpsert{
		Platform: "reddit", ExternalID: "t1_1", Kind: "comment", Title: "VV Puram", BodyRaw: otherLong,
		BodyFormat: model.FormatMarkdown, RawHash: model.RawHash("VV Puram", otherLong),
	}); err != nil {
		t.Fatal(err)
	}
	e.process(a)
	if got := e.dupOf(b); got != 0 {
		t.Fatalf("stale duplicate_of = %d, want cleared", got)
	}
}

func TestFindDuplicatesShortTexts(t *testing.T) {
	e := newDedupEnv(t)
	s1 := e.insert("", "Meghana Foods biryani is the best in town, go there")
	s2 := e.insert("", "meghana foods biryani is the BEST in town... go there!!") // same folded words
	s3 := e.insert("", "Meghana Foods biryani is the best in town, go there now")
	s4 := e.insert("", "Empire biryani is the worst in town, avoid it")
	s5 := e.insert("", "Thanks!")
	p1 := e.insert("Best biryani in Bangalore?", "Meghana Foods all the way honestly, nothing comes close")
	p2 := e.insert("Where to eat in Hyderabad tonight", "Meghana Foods all the way honestly, nothing comes close")

	if r := e.process(s1); r.DuplicateOf != nil || r.Method != "trigram" {
		t.Fatalf("s1: %+v", r)
	}
	if r := e.process(s2); r.DuplicateOf == nil || *r.DuplicateOf != s1 {
		t.Fatalf("s2 (same folded text) not a duplicate of s1: %+v", r)
	}
	if r := e.process(s3); r.DuplicateOf == nil || *r.DuplicateOf != s1 {
		t.Fatalf("s3 (one word added, trigram >= 0.9) not a duplicate of s1: %+v", r)
	}
	if r := e.process(s4); r.DuplicateOf != nil {
		t.Fatalf("s4 (different opinion) marked duplicate: %+v", r)
	}
	if r := e.process(s5); r.DuplicateOf != nil || r.Method != "" {
		t.Fatalf("s5 (one word) must be skipped: %+v", r)
	}
	e.process(p1)
	if r := e.process(p2); r.DuplicateOf != nil {
		t.Fatalf("same short body under a different title marked duplicate: %+v", r)
	}

	// The similarity the test relies on, measured by pg_trgm itself.
	var sim float64
	if err := e.pool.QueryRow(context.Background(), `SELECT similarity(a.body_text, b.body_text) FROM items a, items b WHERE a.id = $1 AND b.id = $2`, s1, s3).Scan(&sim); err != nil {
		t.Fatal(err)
	}
	t.Logf("similarity(s1, s3) = %.3f", sim)
}
