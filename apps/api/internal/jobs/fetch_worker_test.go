package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/pipeline"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

const asBase = "https://arctic-shift.photon-reddit.com"

// redditPage is a fake Arctic Shift page: two posts (one food related) and a
// comment on the first, created `age` ago.
func redditPage(age time.Duration) model.FetchResult {
	now := time.Now().UTC().Truncate(time.Second)
	p1, p2 := now.Add(-age), now.Add(-age+time.Minute)
	src := asBase + "/api/posts/search?subreddit=bangalore&after=1796000000&limit=100&sort=asc&fields=id"
	return model.FetchResult{
		Payloads: []model.RawPayload{{URL: src, MIME: "application/json", HTTPStatus: 200, FetchedAt: now,
			Body: []byte(`{"data":[{"id":"p1","author":"alice","author_fullname":"t2_alice","title":"Best dosa <3 &amp;","created_utc":1796000000123456789}]}`)}},
		Items: []model.FetchedItem{
			{Platform: model.Reddit, ExternalID: "t1_c1", Kind: model.ItemComment, ParentExternalID: "t3_p1",
				Body: "Try CTR", AuthorHandle: "carol", DiscoveredVia: model.ViaRedditListing, Query: "bangalore",
				SourceURL: src, PublishedAt: &p2, Metrics: map[string]any{"subreddit": "bangalore"}},
			{Platform: model.Reddit, ExternalID: "t3_p1", Kind: model.ItemPost, Title: "Best dosa in Malleshwaram?",
				Body: "Looking for breakfast", AuthorHandle: "alice", DiscoveredVia: model.ViaRedditListing, Query: "bangalore",
				SourceURL: src, PublishedAt: &p1, Metrics: map[string]any{"subreddit": "bangalore", "score": 10}},
			{Platform: model.Reddit, ExternalID: "t3_p2", Kind: model.ItemPost, Title: "Traffic on ORR",
				Body: "Silk board again", AuthorHandle: "bob", DiscoveredVia: model.ViaRedditListing, Query: "bangalore",
				SourceURL: src, PublishedAt: &p2, Metrics: map[string]any{"subreddit": "bangalore", "score": 3}},
		},
		Next:     model.Cursor{WatermarkTS: &p2, WatermarkID: "t3_p2"},
		Pages:    1,
		Requests: 1,
		Done:     true,
	}
}

func TestFetchWorkerStoresBatchInOneTransaction(t *testing.T) {
	fc := &fakeConn{platform: model.Reddit}
	fc.fetch = func(context.Context, model.Target, model.Cursor, connectors.Budget) (model.FetchResult, error) {
		return redditPage(2 * time.Hour), nil
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	tg := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	run, args := e.launch(t, tg.ID)
	w := &fetchWorker{d: e.d, col: e.col, client: e.client}

	if err := w.Work(e.ctx, job(args[0], 1, 6)); err != nil {
		t.Fatal(err)
	}
	if b := fc.budgets[0]; b.MaxPages != 5 || b.MaxItems != 200 || b.Known == nil {
		t.Fatalf("budget %+v", b)
	}
	// Known (the search-feed "under 10% new" rule) reads stored items.
	known, err := fc.budgets[0].Known(e.ctx, []string{"t3_p1", "t3_unknown"})
	if err != nil || !known["t3_p1"] || known["t3_unknown"] {
		t.Fatalf("known %v err %v", known, err)
	}
	// Items: raw handles never stored, author hashed with the salt.
	if n := e.count(t, `SELECT count(*) FROM items WHERE platform='reddit'`); n != 3 {
		t.Fatalf("items %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE author_hash IN ('alice','bob','carol')`); n != 0 {
		t.Fatal("raw author handle stored")
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE external_id='t3_p1' AND author_hash=$1`,
		pipeline.AuthorHash(testSalt, "reddit", "alice")); n != 1 {
		t.Fatal("author hash mismatch")
	}
	// Comment parent resolved although the comment came first in the batch.
	if n := e.count(t, `SELECT count(*) FROM items c JOIN items p ON p.id = c.parent_item_id
		WHERE c.external_id='t1_c1' AND p.external_id='t3_p1'`); n != 1 {
		t.Fatal("comment parent not resolved")
	}
	// item_sources: canonical URL without paging params, linked to run/job/snapshot.
	var src string
	var snap *int64
	if err := e.d.Pool.QueryRow(e.ctx, `SELECT source_url, snapshot_id FROM item_sources s JOIN items i ON i.id=s.item_id
		WHERE i.external_id='t3_p1' AND s.run_id=$1 AND s.job_id=$2 AND s.discovered_via='reddit_listing' AND s.query='bangalore'`,
		run.ID, args[0].CrawlJobID).Scan(&src, &snap); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(src, "after=") || strings.Contains(src, "limit=") || snap == nil {
		t.Fatalf("source %s snapshot %v", src, snap)
	}
	if n := e.count(t, `SELECT count(*) FROM snapshots`); n != 1 {
		t.Fatalf("snapshots %d", n)
	}
	// The snapshot keeps the body but not the raw handles, and its URL is canonical-safe.
	var raw, snapURL string
	if err := e.d.Pool.QueryRow(e.ctx, `SELECT convert_from(raw, 'UTF8'), url FROM snapshots`).Scan(&raw, &snapURL); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "alice") || !strings.Contains(raw, pipeline.AuthorHash(testSalt, "reddit", "alice")) ||
		!strings.Contains(raw, "1796000000123456789") || !strings.Contains(raw, "Best dosa <3 &amp;") ||
		!strings.HasPrefix(snapURL, asBase+"/api/posts/search?") {
		t.Fatalf("snapshot %s body %s", snapURL, raw)
	}
	// Cursor advanced, crawl job and run finished.
	cur, _ := db.GetCursor(e.ctx, e.d.Pool, tg.ID)
	if cur.WatermarkID != "t3_p2" || cur.WatermarkTS == nil {
		t.Fatalf("cursor %+v", cur)
	}
	cj := e.crawlJob(t, args[0].CrawlJobID)
	if cj.Status != "succeeded" || cj.ItemsNew != 3 || cj.QuotaUsed != 1 || cj.Attempts != 1 {
		t.Fatalf("crawl job %+v", cj)
	}
	if r, _ := db.GetRun(e.ctx, e.d.Pool, run.ID); r.Status != "succeeded" {
		t.Fatalf("run status %s", r.Status)
	}
	// Jobs inserted in the same transaction: 3 process_item + 2 reddit_refetch.
	if n := e.count(t, `SELECT count(*) FROM river_job WHERE kind='process_item'`); n != 3 {
		t.Fatalf("process jobs %d", n)
	}
	var due time.Time
	if err := e.d.Pool.QueryRow(e.ctx, `SELECT scheduled_at FROM river_job WHERE kind='reddit_refetch' AND args->>'post_id'='t3_p1'`).Scan(&due); err != nil {
		t.Fatal(err)
	}
	p1 := time.Now().Add(-2 * time.Hour)
	if due.Before(p1.Add(48*time.Hour)) || due.After(p1.Add(49*time.Hour)) || due.UTC().Minute() != 0 {
		t.Fatalf("refetch due %v", due)
	}
	if n := e.count(t, `SELECT count(*) FROM river_job WHERE kind='reddit_refetch'`); n != 2 {
		t.Fatalf("refetch jobs %d", n)
	}

	// The same content again (next run): nothing new, no new process jobs,
	// discovery seen again, refetch jobs not duplicated.
	_, args2 := e.launchNextHour(t, tg.ID)
	if err := w.Work(e.ctx, job(args2[0], 1, 6)); err != nil {
		t.Fatal(err)
	}
	cj2 := e.crawlJob(t, args2[0].CrawlJobID)
	if cj2.ItemsNew != 0 || cj2.ItemsUpdated != 0 {
		t.Fatalf("second run %+v", cj2)
	}
	if n := e.count(t, `SELECT count(*) FROM river_job WHERE kind='process_item'`); n != 3 {
		t.Fatalf("process jobs after unchanged refetch %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM river_job WHERE kind='reddit_refetch'`); n != 2 {
		t.Fatalf("refetch jobs %d", n)
	}
}

// launchNextHour creates a run for targets whose fetch job this hour already
// exists: River would skip it, so the test builds the crawl job directly.
func (e *env) launchNextHour(t *testing.T, ids ...int64) (db.Run, []FetchArgs) {
	t.Helper()
	run, err := db.CreateRun(e.ctx, e.d.Pool, db.NewRun{Trigger: model.TriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	var out []FetchArgs
	for _, id := range ids {
		cj, err := db.EnsureCrawlJob(e.ctx, e.d.Pool, run.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		tg, _ := db.GetTarget(e.ctx, e.d.Pool, id)
		out = append(out, FetchArgs{RunID: run.ID, TargetID: id, CrawlJobID: cj.ID, Platform: tg.Platform, Trigger: model.TriggerManual})
	}
	return run, out
}

func TestFetchWorkerFailureLeavesCursorAndItemsUntouched(t *testing.T) {
	fc := &fakeConn{platform: model.Reddit}
	fc.fetch = func(context.Context, model.Target, model.Cursor, connectors.Budget) (model.FetchResult, error) {
		res := redditPage(time.Hour)
		res.Items[2].SourceURL = "" // fails inside the transaction, after other upserts
		return res, nil
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	tg := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	run, args := e.launch(t, tg.ID)
	w := &fetchWorker{d: e.d, col: e.col, client: e.client}

	err := w.Work(e.ctx, job(args[0], 1, 6))
	if err == nil || !strings.Contains(err.Error(), "no source url") {
		t.Fatalf("want store error, got %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM items`); n != 0 {
		t.Fatalf("items committed despite failure: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM snapshots`) + e.count(t, `SELECT count(*) FROM river_job WHERE kind <> 'fetch_target'`); n != 0 {
		t.Fatalf("snapshots/jobs committed despite failure: %d", n)
	}
	if cur, _ := db.GetCursor(e.ctx, e.d.Pool, tg.ID); cur.WatermarkTS != nil {
		t.Fatalf("cursor advanced on failure: %+v", cur)
	}
	cj := e.crawlJob(t, args[0].CrawlJobID)
	if cj.Status != "queued" || cj.Error == nil {
		t.Fatalf("crawl job after retryable failure %+v", cj)
	}
	// Final attempt: the crawl job fails and the run closes.
	if err := w.Work(e.ctx, job(args[0], 6, 6)); err == nil {
		t.Fatal("want error on final attempt")
	}
	if cj := e.crawlJob(t, args[0].CrawlJobID); cj.Status != "failed" || cj.Attempts != 2 {
		t.Fatalf("crawl job after final attempt %+v", cj)
	}
	if r, _ := db.GetRun(e.ctx, e.d.Pool, run.ID); r.Status != "failed" {
		t.Fatalf("run %s", r.Status)
	}
}

func TestFetchWorkerBlockedSnoozes(t *testing.T) {
	until := time.Now().Add(10 * time.Minute)
	fc := &fakeConn{platform: model.Reddit}
	fc.fetch = func(context.Context, model.Target, model.Cursor, connectors.Budget) (model.FetchResult, error) {
		res := redditPage(time.Hour)
		return res, &ratelimit.BlockedError{Platform: "reddit", Kind: ratelimit.KindBreaker, Until: until, Reason: "breaker open"}
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	tg := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	run, args := e.launch(t, tg.ID)
	w := &fetchWorker{d: e.d, col: e.col, client: e.client}

	err := w.Work(e.ctx, job(args[0], 1, 6))
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration < 9*time.Minute || snooze.Duration > 10*time.Minute {
		t.Fatalf("want ~10m snooze, got %v", err)
	}
	if cj := e.crawlJob(t, args[0].CrawlJobID); cj.Status != "snoozed" {
		t.Fatalf("crawl job %+v", cj)
	}
	if n := e.count(t, `SELECT count(*) FROM items`); n != 0 {
		t.Fatal("blocked fetch stored items")
	}
	if r, _ := db.GetRun(e.ctx, e.d.Pool, run.ID); r.Status != "running" {
		t.Fatalf("run closed while a job is snoozed: %s", r.Status)
	}

	// A block days away is capped at 24h.
	until = time.Now().Add(72 * time.Hour)
	err = w.Work(e.ctx, job(args[0], 1, 6))
	if !errors.As(err, &snooze) || snooze.Duration != maxSnooze {
		t.Fatalf("snooze not capped: %v", err)
	}
}

func TestFetchWorkerTerminalOutcomes(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status string
		cancel bool
	}{
		{"skip", &connectors.SkipError{Reason: "hashtags disabled"}, "skipped", false},
		{"permanent", connectors.Permanent(errors.New("HTTP 400 bad subreddit")), "failed", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fc := &fakeConn{platform: model.Reddit}
			fc.fetch = func(context.Context, model.Target, model.Cursor, connectors.Budget) (model.FetchResult, error) {
				return model.FetchResult{}, c.err
			}
			e := newEnv(t, connectors.Registry{model.Reddit: fc})
			tg := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
			run, args := e.launch(t, tg.ID)
			err := (&fetchWorker{d: e.d, col: e.col, client: e.client}).Work(e.ctx, job(args[0], 1, 6))
			var cancel *river.JobCancelError
			if errors.As(err, &cancel) != c.cancel || (!c.cancel && err != nil) {
				t.Fatalf("err %v", err)
			}
			if cj := e.crawlJob(t, args[0].CrawlJobID); cj.Status != c.status {
				t.Fatalf("status %s", cj.Status)
			}
			if r, _ := db.GetRun(e.ctx, e.d.Pool, run.ID); r.Status == "running" {
				t.Fatal("run not closed")
			}
		})
	}
}

func TestFetchWorkerNotConfiguredPlatform(t *testing.T) {
	// No Meta token: the real registry leaves Instagram out with a reason.
	e := newEnv(t, nil)
	if _, ok := e.col.reg[model.Instagram]; ok {
		t.Fatal("instagram registered without a token")
	}
	if _, ok := e.col.reg[model.Reddit]; !ok {
		t.Fatal("arctic shift not registered")
	}
	tg := e.target(t, model.Instagram, model.KindIGAccount, "meghana.foods")
	_, args := e.launch(t, tg.ID)
	err := (&fetchWorker{d: e.d, col: e.col, client: e.client}).Work(e.ctx, job(args[0], 1, 6))
	var cancel *river.JobCancelError
	if !errors.As(err, &cancel) || !errors.Is(err, connectors.ErrNotConfigured) {
		t.Fatalf("err %v", err)
	}
	cj := e.crawlJob(t, args[0].CrawlJobID)
	if cj.Status != "failed" || cj.Error == nil || !strings.Contains(*cj.Error, "META_ACCESS_TOKEN") {
		t.Fatalf("crawl job %+v", cj)
	}
}

func TestFetchWorkerRefusesWithoutSalt(t *testing.T) {
	fc := &fakeConn{platform: model.Reddit}
	fc.fetch = func(context.Context, model.Target, model.Cursor, connectors.Budget) (model.FetchResult, error) {
		return redditPage(time.Hour), nil
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	e.d.Cfg.Env.AuthorHashSalt = ""
	tg := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	_, args := e.launch(t, tg.ID)
	err := (&fetchWorker{d: e.d, col: e.col, client: e.client}).Work(e.ctx, job(args[0], 1, 6))
	var cancel *river.JobCancelError
	if !errors.As(err, &cancel) || fc.calls != 0 {
		t.Fatalf("err %v calls %d", err, fc.calls)
	}
	if n := e.count(t, `SELECT count(*) FROM items`); n != 0 {
		t.Fatal("items stored without salt")
	}
}

func TestFetchWorkerRunOverridesBudget(t *testing.T) {
	fc := &fakeConn{platform: model.Reddit}
	fc.fetch = func(context.Context, model.Target, model.Cursor, connectors.Budget) (model.FetchResult, error) {
		return model.FetchResult{Done: true}, nil
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	tg := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	_, args := e.launch(t, tg.ID)
	from := time.Now().Add(-24 * time.Hour)
	a := args[0]
	a.MaxPages, a.MaxItems, a.DateFrom = 1, 50, &from
	if err := (&fetchWorker{d: e.d, col: e.col, client: e.client}).Work(e.ctx, job(a, 1, 6)); err != nil {
		t.Fatal(err)
	}
	if b := fc.budgets[0]; b.MaxPages != 1 || b.MaxItems != 50 || b.DateFrom == nil || !b.DateFrom.Equal(from) {
		t.Fatalf("budget %+v", b)
	}
	// A finished crawl job is not fetched again.
	if err := (&fetchWorker{d: e.d, col: e.col, client: e.client}).Work(e.ctx, job(a, 2, 6)); err != nil || fc.calls != 1 {
		t.Fatalf("re-run of finished job: err=%v calls=%d", err, fc.calls)
	}
}
