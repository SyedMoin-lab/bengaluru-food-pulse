package jobs

import (
	"encoding/json"
	"errors"
	"testing"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
)

func TestLaunchRunEnqueuesOncePerTargetPerHour(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	r1 := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	r2 := e.target(t, model.Reddit, model.KindSubreddit, "hyderabad")
	y1 := e.target(t, model.YouTube, model.KindChannel, "UCabc")
	off := false
	if _, _, err := db.CreateTarget(e.ctx, e.d.Pool, db.NewTarget{Platform: "reddit", Kind: model.KindSubreddit, Value: "chennai", Enabled: &off}); err != nil {
		t.Fatal(err)
	}

	run, res, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerSchedule})
	if err != nil {
		t.Fatal(err)
	}
	if res.Enqueued != 3 || res.Duplicates != 0 || run.Status != "running" {
		t.Fatalf("first launch %+v status %s", res, run.Status)
	}
	if p, _ := db.RunPurpose(e.ctx, e.d.Pool, run.ID); p != db.PurposeFull {
		t.Fatalf("purpose %s", p)
	}
	var stats map[string]any
	_ = json.Unmarshal(run.Stats, &stats)
	if stats["purpose"] != "full" {
		t.Fatalf("stats %s", run.Stats)
	}
	rows, err := e.d.Pool.Query(e.ctx, `SELECT queue, priority, (args->>'target_id')::bigint FROM river_job WHERE kind='fetch_target' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	queues := map[int64]string{}
	for rows.Next() {
		var q string
		var prio int
		var tid int64
		if err := rows.Scan(&q, &prio, &tid); err != nil {
			t.Fatal(err)
		}
		if prio != 3 {
			t.Fatalf("scheduled priority %d", prio)
		}
		queues[tid] = q
	}
	rows.Close()
	if queues[r1.ID] != QueueFetchReddit || queues[r2.ID] != QueueFetchReddit || queues[y1.ID] != QueueFetchYouTube || len(queues) != 3 {
		t.Fatalf("queues %v", queues)
	}
	jobs, _ := db.ListCrawlJobs(e.ctx, e.d.Pool, run.ID)
	for _, j := range jobs {
		if j.RiverJobID == nil || j.Status != "queued" {
			t.Fatalf("crawl job %+v", j)
		}
	}

	// Same hour again: every target is a duplicate, the run closes at once.
	run2, res2, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Enqueued != 0 || res2.Duplicates != 3 || run2.Status != "succeeded" {
		t.Fatalf("second launch %+v status %s", res2, run2.Status)
	}
	if n := e.count(t, `SELECT count(*) FROM crawl_jobs WHERE run_id=$1 AND status='skipped'`, run2.ID); n != 3 {
		t.Fatalf("skipped jobs %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM river_job WHERE kind='fetch_target'`); n != 3 {
		t.Fatalf("river jobs %d", n)
	}
}

func TestLaunchRunPollBackfillAndValidation(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	r1 := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	e.target(t, model.YouTube, model.KindQuery, "dosa")
	r2 := e.target(t, model.Reddit, model.KindSubreddit, "mumbai")

	run, res, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerSchedule, RedditPoll: true, TargetIDs: []int64{r1.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Enqueued != 1 {
		t.Fatalf("poll %+v", res)
	}
	if p, _ := db.RunPurpose(e.ctx, e.d.Pool, run.ID); p != db.PurposeRedditPoll {
		t.Fatalf("purpose %s", p)
	}
	// Poll runs do not count for the catch-up rule.
	if last, err := db.LastFullRunAt(e.ctx, e.d.Pool, model.TriggerSchedule, model.TriggerCatchup); err != nil || last != nil {
		t.Fatalf("last full run %v err %v", last, err)
	}

	// Backfill runs get priority 4.
	if _, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerManual, Backfill: true, TargetIDs: []int64{r2.ID},
		MaxPages: 1}); err != nil {
		t.Fatal(err)
	}
	var prio, maxPages int
	if err := e.d.Pool.QueryRow(e.ctx, `SELECT priority, COALESCE((args->>'max_pages')::int, 0) FROM river_job
		WHERE kind='fetch_target' AND (args->>'target_id')::bigint=$1`, r2.ID).Scan(&prio, &maxPages); err != nil {
		t.Fatal(err)
	}
	if prio != 4 || maxPages != 1 {
		t.Fatalf("backfill priority %d max_pages %d", prio, maxPages)
	}

	// Validation.
	if _, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: "cron"}); !errors.Is(err, ErrNoTrigger) {
		t.Fatalf("bad trigger: %v", err)
	}
	if _, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerPrompt}); err == nil {
		t.Fatal("prompt run without a prompt accepted")
	}
	// A prompt run uses priority 1.
	prompt := "biryani in hyderabad"
	e.target(t, model.Reddit, model.KindSubreddit, "hyderabad")
	h, _ := db.ListTargets(e.ctx, e.d.Pool, db.TargetFilter{Platform: "reddit"})
	var hid int64
	for _, tg := range h {
		if tg.Value == "hyderabad" {
			hid = tg.ID
		}
	}
	if _, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerPrompt, UserPrompt: &prompt, TargetIDs: []int64{hid}}); err != nil {
		t.Fatal(err)
	}
	if err := e.d.Pool.QueryRow(e.ctx, `SELECT priority FROM river_job WHERE kind='fetch_target' AND (args->>'target_id')::bigint=$1`, hid).Scan(&prio); err != nil || prio != 1 {
		t.Fatalf("prompt priority %d err %v", prio, err)
	}
}
