package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/match"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/pipeline"
	"food-pulse/api/internal/testdb"
)

// syncBuffer is a log sink safe for River's and the workers' goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type e2e struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	deps   *Deps
	logs   *syncBuffer
	runID  int64
	jobIDs map[string]int64 // subreddit -> crawl_jobs.id
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	pool := testdb.New(t, true)
	ctx := context.Background()
	logs := &syncBuffer{}
	e := &e2e{t: t, ctx: ctx, pool: pool, logs: logs, jobIDs: map[string]int64{},
		deps: &Deps{Cfg: config.Default(), Pool: pool, Log: slog.New(slog.NewJSONHandler(logs, nil))}}
	run, err := db.CreateRun(ctx, pool, db.NewRun{Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	e.runID = run.ID
	for _, sub := range []string{"bangalore", "bangalorefoodies"} {
		var target int64
		if err := pool.QueryRow(ctx, `SELECT id FROM targets WHERE platform = 'reddit' AND value = $1`, sub).Scan(&target); err != nil {
			t.Fatal(err)
		}
		j, err := db.EnsureCrawlJob(ctx, pool, run.ID, target)
		if err != nil {
			t.Fatal(err)
		}
		e.jobIDs[sub] = j.ID
	}
	return e
}

func (e *e2e) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *e2e) restaurant(name, region string) int64 {
	e.t.Helper()
	var id int64
	if err := e.pool.QueryRow(e.ctx, `
		INSERT INTO restaurants (name, name_norm, region_id, status)
		VALUES ($1, $2, (SELECT id FROM regions WHERE name = $3), 'approved') RETURNING id`,
		name, match.NormalizeName(name), region).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// post stores a Reddit post the way the fetch side does: item row with a
// hashed author, plus the discovery path through the subreddit's crawl job.
func (e *e2e) post(externalID, sub, title, body string) db.ItemUpsertResult {
	e.t.Helper()
	r, err := db.UpsertItem(e.ctx, e.pool, db.ItemUpsert{
		Platform: "reddit", ExternalID: externalID, Kind: "post",
		URL:   "https://www.reddit.com/r/" + sub + "/comments/" + externalID + "/x/",
		Title: title, BodyRaw: body, BodyFormat: model.FormatMarkdown,
		AuthorHash: pipeline.AuthorHash("test-salt", "reddit", "u/SomeFoodie"),
		RawHash:    model.RawHash(title, body),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	job := e.jobIDs[sub]
	if _, err := db.UpsertItemSource(e.ctx, e.pool, db.ItemSource{ItemID: r.ID, SourceURL: "https://www.reddit.com/r/" + sub + "/new",
		DiscoveredVia: "reddit_listing", RunID: &e.runID, JobID: &job}); err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *e2e) process(p *processor, id int64, version int, force bool) processResult {
	e.t.Helper()
	res, err := p.process(e.ctx, ProcessItemArgs{ItemID: id, Version: version, RunID: e.runID}, 4242, p.inserter, force)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

// snapshot dumps every row processing can touch, timestamps included.
func (e *e2e) snapshot() string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(e.ctx, `
		SELECT jsonb_build_object(
		  'items',       (SELECT jsonb_agg(to_jsonb(i) ORDER BY id) FROM items i),
		  'mentions',    (SELECT jsonb_agg(to_jsonb(m) ORDER BY id) FROM mentions m),
		  'restaurants', (SELECT jsonb_agg(to_jsonb(r) ORDER BY id) FROM restaurants r),
		  'extractions', (SELECT jsonb_agg(to_jsonb(x) ORDER BY id) FROM extractions x),
		  'jobs',        (SELECT jsonb_agg(jsonb_build_object('id', id, 'kind', kind, 'queue', queue, 'args', args) ORDER BY id) FROM river_job)
		)::text`).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *e2e) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

const (
	reviewTitle = "Best biryani in Kormangala?"
	reviewBody  = "Tried **Meghana Foods** last week, the boneless biryani was great.\n\n" +
		"Menu: [zomato](https://www.zomato.com/bangalore/meghana-foods?utm_source=reddit&utm_medium=share)\n\n" +
		"&lt;script&gt;alert('x')&lt;/script&gt; <img src=x onerror=alert(1)>\n\n" +
		"Address: 80 Feet Road, 560034"
	askTitle = "Good dosa places in Indiranagar?"
	askBody  = "Looking for crispy masala dosa near the metro station, any suggestions?"
)

func TestProcessItemEndToEnd(t *testing.T) {
	e := newE2E(t)
	meghana := e.restaurant("Meghana Foods", "Koramangala")
	p := newProcessor(e.deps)
	ins, err := InsertOnlyClient(e.pool)
	if err != nil {
		t.Fatal(err)
	}
	p.inserter = ins

	review := e.post("t3_e2e1", "bangalore", reviewTitle, reviewBody)
	ask := e.post("t3_e2e2", "bangalore", askTitle, askBody)
	cross := e.post("t3_e2e3", "bangalorefoodies", reviewTitle, reviewBody) // a crosspost: same text

	// ---- first pass
	r1 := e.process(p, review.ID, 1, false)
	if r1.Outcome != OutcomeProcessed {
		t.Fatalf("outcome = %s", r1.Outcome)
	}
	var (
		bodyMD, bodyText, method string
		links                    []string
		regionName               string
		strength                 float64
		processed                int
		needs                    bool
		foodRelated              bool
		enrich                   *string
		words                    int
		simhash                  *int64
		hash                     []byte
	)
	if err := e.pool.QueryRow(e.ctx, `
		SELECT i.body_md, i.body_text, i.links, r.name, i.region_method, i.region_strength::float8, i.processed_version,
		       i.needs_processing, i.food_related, i.enrich_reason, i.word_count, i.simhash, i.content_hash
		FROM items i JOIN regions r ON r.id = i.region_id WHERE i.id = $1`, review.ID).
		Scan(&bodyMD, &bodyText, &links, &regionName, &method, &strength, &processed, &needs, &foodRelated, &enrich,
			&words, &simhash, &hash); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(bodyMD); i++ {
		if bodyMD[i] == '\\' {
			i++
		} else if bodyMD[i] == '<' {
			t.Fatalf("raw HTML in body_md: %q", bodyMD)
		}
	}
	if !strings.Contains(bodyMD, "[zomato](https://www.zomato.com/bangalore/meghana-foods)") {
		t.Errorf("body_md link not cleaned: %q", bodyMD)
	}
	if len(links) != 1 || links[0] != "https://www.zomato.com/bangalore/meghana-foods" {
		t.Errorf("links = %q", links)
	}
	if !strings.Contains(bodyText, "Tried Meghana Foods last week") || strings.Contains(bodyText, "**") {
		t.Errorf("body_text = %q", bodyText)
	}
	// Target r/bangalore (Bengaluru), refined by "Kormangala", confirmed by 560034.
	if regionName != "Koramangala" || method != "target+gazetteer+pincode" || strength < 0.98 || strength > 0.99 {
		t.Errorf("region = %s/%s/%v", regionName, method, strength)
	}
	if processed != 1 || needs || !foodRelated || enrich != nil || words == 0 || simhash == nil || len(hash) != 32 {
		t.Errorf("processed columns: pv=%d needs=%v food=%v enrich=%v words=%d", processed, needs, foodRelated, enrich, words)
	}
	m, ok := r1.Mentions[meghana]
	if !ok || m.ReviewStatus != match.StatusApproved || m.Evidence.Method != match.MethodAlias {
		t.Fatalf("Meghana mention = %+v", r1.Mentions)
	}
	if n := e.count(`SELECT count(*) FROM extractions WHERE item_id = $1 AND item_version = 1 AND prompt_id = 'rules_v1'
		AND prompt_sha256 = $2 AND model IS NULL`, review.ID, RulesPromptSHA256); n != 2 {
		t.Fatalf("rule extraction rows = %d, want alias + trigram", n)
	}

	r2 := e.process(p, ask.ID, 1, false)
	if r2.EnrichReason == "" || !strings.HasPrefix(r2.EnrichReason, "food_related;no_rule_match") || !r2.Enqueued {
		t.Fatalf("ambiguous item: reason %q enqueued %v", r2.EnrichReason, r2.Enqueued)
	}
	var enrichArgs EnrichLLMArgs
	var rawArgs []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT args FROM river_job WHERE kind = 'enrich_llm'`).Scan(&rawArgs); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawArgs, &enrichArgs); err != nil {
		t.Fatal(err)
	}
	if enrichArgs.ItemID != ask.ID || enrichArgs.Version != 1 || enrichArgs.Tier != "ollama" || enrichArgs.RunID != e.runID ||
		enrichArgs.Reason != r2.EnrichReason {
		t.Fatalf("enrich args = %+v", enrichArgs)
	}

	r3 := e.process(p, cross.ID, 1, false)
	if r3.Dedup.DuplicateOf == nil || *r3.Dedup.DuplicateOf != review.ID {
		t.Fatalf("crosspost not marked duplicate of %d: %+v", review.ID, r3.Dedup)
	}
	if r3.EnrichReason != "" {
		t.Errorf("duplicate enriched: %q", r3.EnrichReason)
	}
	if n := e.count(`SELECT source_count FROM restaurants WHERE id = $1`, meghana); n != 1 {
		t.Errorf("source_count = %d, want 1 (the crosspost counts once)", n)
	}

	// ---- idempotency: the same jobs again leave identical rows
	before := e.snapshot()
	for _, id := range []int64{review.ID, ask.ID, cross.ID} {
		if r := e.process(p, id, 1, false); r.Outcome != OutcomeDone {
			t.Fatalf("second run of %d: outcome %s, want %s", id, r.Outcome, OutcomeDone)
		}
	}
	if after := e.snapshot(); after != before {
		t.Fatalf("a skipped rerun changed rows:\nbefore %s\nafter  %s", before, after)
	}
	// Forced full reprocessing of the same versions: still identical,
	// updated_at and job rows included.
	for _, id := range []int64{review.ID, ask.ID, cross.ID} {
		r := e.process(p, id, 1, true)
		if r.Outcome != OutcomeProcessed || r.Enqueued {
			t.Fatalf("forced rerun of %d: outcome %s enqueued %v", id, r.Outcome, r.Enqueued)
		}
	}
	if after := e.snapshot(); after != before {
		t.Fatalf("forced reprocessing changed rows:\nbefore %s\nafter  %s", before, after)
	}
	if n := e.count(`SELECT count(*) FROM river_job WHERE kind = 'enrich_llm'`); n != 1 {
		t.Fatalf("enrich jobs = %d, want exactly 1", n)
	}

	// ---- version guard
	edited := e.post("t3_e2e1", "bangalore", reviewTitle, reviewBody+"\n\nEdit: went again, still the best biryani in town.")
	if edited.Version != 2 {
		t.Fatalf("edit did not bump the version: %+v", edited)
	}
	snapV1 := e.snapshot()
	if r := e.process(p, review.ID, 1, false); r.Outcome != OutcomeVersion {
		t.Fatalf("stale job outcome = %s, want %s", r.Outcome, OutcomeVersion)
	}
	if r := e.process(p, review.ID, 1, true); r.Outcome != OutcomeVersion {
		t.Fatalf("stale forced job outcome = %s, want %s", r.Outcome, OutcomeVersion)
	}
	if e.snapshot() != snapV1 {
		t.Fatal("a stale-version job wrote rows")
	}
	if r := e.process(p, review.ID, 3, false); r.Outcome != OutcomeVersion {
		t.Fatalf("future-version job outcome = %s", r.Outcome)
	}
	rv2 := e.process(p, review.ID, 2, false)
	if rv2.Outcome != OutcomeProcessed {
		t.Fatalf("v2 outcome = %s", rv2.Outcome)
	}
	if n := e.count(`SELECT processed_version FROM items WHERE id = $1 AND NOT needs_processing AND body_text LIKE '%Edit: went again%'`, review.ID); n != 2 {
		t.Fatalf("processed_version = %d after v2", n)
	}
	if n := e.count(`SELECT count(*) FROM extractions WHERE item_id = $1`, review.ID); n != 4 {
		t.Fatalf("extractions = %d, want 2 per version", n)
	}
	// The crosspost stays a duplicate exactly when the edited original still matches it.
	still := false
	for _, c := range rv2.Dedup.Candidates {
		still = still || c == cross.ID
	}
	var dupOf *int64
	if err := e.pool.QueryRow(e.ctx, `SELECT duplicate_of FROM items WHERE id = $1`, cross.ID).Scan(&dupOf); err != nil {
		t.Fatal(err)
	}
	if still != (dupOf != nil) {
		t.Fatalf("crosspost duplicate_of = %v, candidates %v", dupOf, rv2.Dedup.Candidates)
	}

	// ---- skips
	e.exec(`UPDATE items SET deleted_at = now() WHERE id = $1`, ask.ID)
	if r := e.process(p, ask.ID, 1, true); r.Outcome != OutcomeDeleted {
		t.Fatalf("deleted item outcome = %s", r.Outcome)
	}
	if r := e.process(p, 999999, 1, false); r.Outcome != OutcomeMissing {
		t.Fatalf("missing item outcome = %s", r.Outcome)
	}

	// ---- structured logs: run_id, job_id, platform, item_id; no author data
	var sawProcessed bool
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if rec["msg"] == "item processed" {
			sawProcessed = true
			for _, k := range []string{"run_id", "job_id", "platform", "item_id"} {
				if _, ok := rec[k]; !ok {
					t.Errorf("log record lacks %s: %v", k, rec)
				}
			}
		}
	}
	if !sawProcessed {
		t.Fatal("no 'item processed' log record")
	}
	if strings.Contains(strings.ToLower(e.logs.String()), "somefoodie") {
		t.Fatal("raw author handle in logs")
	}
	if n := e.count(`SELECT count(*) FROM items WHERE author_hash ILIKE '%somefoodie%'`); n != 0 {
		t.Fatal("raw author handle stored")
	}
}

// bumpingInserter simulates a newer version landing while the job runs: it
// bumps the item's version from another connection when the enrich job is
// inserted (after mentions and extractions were written in the job's tx).
type bumpingInserter struct {
	pool   *pgxpool.Pool
	itemID int64
}

func (b bumpingInserter) InsertTx(ctx context.Context, _ pgx.Tx, _ river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	_, err := b.pool.Exec(ctx, `UPDATE items SET version = version + 1, needs_processing = true WHERE id = $1`, b.itemID)
	return &rivertype.JobInsertResult{}, err
}

func TestProcessItemSupersededRollsBack(t *testing.T) {
	e := newE2E(t)
	e.restaurant("Meghana Foods", "Koramangala")
	ask := e.post("t3_sup", "bangalore", askTitle, askBody)
	p := newProcessor(e.deps)
	p.inserter = bumpingInserter{pool: e.pool, itemID: ask.ID}

	r := e.process(p, ask.ID, 1, false)
	if r.Outcome != OutcomeSuperseded {
		t.Fatalf("outcome = %s, want %s", r.Outcome, OutcomeSuperseded)
	}
	if n := e.count(`SELECT count(*) FROM extractions WHERE item_id = $1`, ask.ID); n != 0 {
		t.Fatalf("extractions written by a rolled-back job: %d", n)
	}
	if n := e.count(`SELECT processed_version FROM items WHERE id = $1 AND body_md IS NULL AND enrich_reason IS NULL`, ask.ID); n != 0 {
		t.Fatalf("processed_version = %d after rollback", n)
	}
}

func TestProcessItemWithoutEnrichWorkerKeepsReason(t *testing.T) {
	e := newE2E(t)
	ask := e.post("t3_nowk", "bangalore", askTitle, askBody)
	// A client with only the process worker registered (as before phase 3,
	// or a deployment without the enrich worker): River rejects the
	// enrich_llm kind at insert time and the reason is kept for backfill.
	w := river.NewWorkers()
	if err := addProcessWorkers(w, e.deps); err != nil {
		t.Fatal(err)
	}
	client, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{Workers: w})
	if err != nil {
		t.Fatal(err)
	}
	p := newProcessor(e.deps)
	p.inserter = client
	r := e.process(p, ask.ID, 1, false)
	if r.Outcome != OutcomeProcessed || r.Enqueued || r.EnrichReason == "" {
		t.Fatalf("outcome %s enqueued %v reason %q", r.Outcome, r.Enqueued, r.EnrichReason)
	}
	if n := e.count(`SELECT count(*) FROM items WHERE id = $1 AND enrich_reason IS NOT NULL AND processed_version = 1`, ask.ID); n != 1 {
		t.Fatal("enrich_reason not kept for backfill")
	}
	if n := e.count(`SELECT count(*) FROM river_job WHERE kind = 'enrich_llm'`); n != 0 {
		t.Fatalf("enrich jobs = %d", n)
	}
	if !strings.Contains(e.logs.String(), "enrich_llm worker not registered") {
		t.Error("missing warning log")
	}
}

func TestProcessWorkerThroughRiverClient(t *testing.T) {
	e := newE2E(t)
	ask := e.post("t3_river", "bangalore", askTitle, askBody)
	// Both LLM tiers off: the enrich job is inserted and then skips without
	// any network call.
	e.deps.Extra = map[string]any{ExtraOllama: nil, ExtraClaude: nil}
	client, err := NewClient(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	events, cancel := client.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer cancel()
	ctx, stop := context.WithTimeout(e.ctx, 30*time.Second)
	defer stop()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer scancel()
		_ = client.Stop(sctx)
	}()
	ins, err := client.Insert(ctx, ProcessItemArgs{ItemID: ask.ID, Version: 1, RunID: e.runID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Same args again: River uniqueness makes it a no-op.
	again, err := client.Insert(ctx, ProcessItemArgs{ItemID: ask.ID, Version: 1, RunID: e.runID}, nil)
	if err != nil || !again.UniqueSkippedAsDuplicate {
		t.Fatalf("duplicate process job inserted: %+v %v", again, err)
	}
	// The enrich job it hands off may finish too; wait for the process job's
	// own event.
	for done := false; !done; {
		select {
		case ev := <-events:
			if ev.Job.ID != ins.Job.ID {
				continue
			}
			if ev.Kind != river.EventKindJobCompleted || ev.Job.Queue != QueueProcess {
				t.Fatalf("event = %s for job %d (%s), errors %v", ev.Kind, ev.Job.ID, ev.Job.Kind, ev.Job.Errors)
			}
			done = true
		case <-ctx.Done():
			t.Fatal("process_item job did not complete")
		}
	}
	if n := e.count(`SELECT count(*) FROM items WHERE id = $1 AND processed_version = 1 AND enrich_reason IS NOT NULL`, ask.ID); n != 1 {
		t.Fatal("item not processed by the River worker")
	}
	// The worker used the client from its context, which has the enrich_llm
	// worker registered, so the hand-off is a real insert.
	if n := e.count(`SELECT count(*) FROM river_job WHERE kind = 'enrich_llm'`); n != 1 {
		t.Errorf("enrich jobs = %d, want 1", n)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, fmt.Sprintf(`"job_id":%d`, ins.Job.ID)) {
		t.Errorf("logs do not carry the River job id %d", ins.Job.ID)
	}
}

func TestProcessItemCopyBeforeOriginalCountsOnce(t *testing.T) {
	e := newE2E(t)
	meghana := e.restaurant("Meghana Foods", "Koramangala")
	p := newProcessor(e.deps)
	ins, err := InsertOnlyClient(e.pool)
	if err != nil {
		t.Fatal(err)
	}
	p.inserter = ins
	orig := e.post("t3_o1", "bangalore", reviewTitle, reviewBody)
	cp := e.post("t3_o2", "bangalorefoodies", reviewTitle, reviewBody)

	e.process(p, cp.ID, 1, false) // the copy first: nothing to point at yet
	if n := e.count(`SELECT source_count FROM restaurants WHERE id = $1`, meghana); n != 1 {
		t.Fatalf("source_count after copy = %d", n)
	}
	r := e.process(p, orig.ID, 1, false)
	if len(r.Dedup.Repoint) != 1 || r.Dedup.Repoint[0] != cp.ID {
		t.Fatalf("original did not re-point the copy: %+v", r.Dedup)
	}
	if n := e.count(`SELECT count(*) FROM items WHERE id = $1 AND duplicate_of = $2`, cp.ID, orig.ID); n != 1 {
		t.Fatal("copy not re-pointed at the original")
	}
	if n := e.count(`SELECT source_count FROM restaurants WHERE id = $1`, meghana); n != 1 {
		t.Fatalf("source_count = %d, want 1 (two copies of one post)", n)
	}
	before := e.snapshot()
	e.process(p, cp.ID, 1, true)
	e.process(p, orig.ID, 1, true)
	if after := e.snapshot(); after != before {
		t.Fatalf("reprocessing changed rows:\n%s", diffJSON(before, after))
	}
}

// diffJSON reports the differing leaves of two JSON documents.
func diffJSON(a, b string) string {
	var x, y any
	_ = json.Unmarshal([]byte(a), &x)
	_ = json.Unmarshal([]byte(b), &y)
	var out []string
	var walk func(path string, x, y any)
	walk = func(path string, x, y any) {
		switch xv := x.(type) {
		case map[string]any:
			yv, _ := y.(map[string]any)
			for k := range xv {
				walk(path+"."+k, xv[k], yv[k])
			}
			for k := range yv {
				if _, ok := xv[k]; !ok {
					walk(path+"."+k, nil, yv[k])
				}
			}
		case []any:
			yv, _ := y.([]any)
			for i := range max(len(xv), len(yv)) {
				var xi, yi any
				if i < len(xv) {
					xi = xv[i]
				}
				if i < len(yv) {
					yi = yv[i]
				}
				walk(fmt.Sprintf("%s[%d]", path, i), xi, yi)
			}
		default:
			if fmt.Sprint(x) != fmt.Sprint(y) {
				out = append(out, fmt.Sprintf("%s: %v -> %v", path, x, y))
			}
		}
	}
	walk("", x, y)
	return strings.Join(out, "\n")
}
