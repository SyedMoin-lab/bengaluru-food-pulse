package jobs

import (
	"errors"
	"testing"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
)

func TestLaunchRunEnqueuesOncePerTargetPerHour(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	r1 := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	r2 := e.target(t, model.Reddit, model.KindSubreddit, "bangalorefoodies")
	i1 := e.target(t, model.Instagram, model.KindIGAccount, "meghana.foods")
	off := false
	if _, _, err := db.CreateTarget(e.ctx, e.d.Pool, db.NewTarget{Platform: "reddit", Kind: model.KindSubreddit, Value: "BangaloreFood", Enabled: &off}); err != nil {
		t.Fatal(err)
	}

	run, res, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerCLI})
	if err != nil {
		t.Fatal(err)
	}
	if res.Enqueued != 3 || res.Duplicates != 0 || run.Status != "running" {
		t.Fatalf("first launch %+v status %s", res, run.Status)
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
		if prio != 1 {
			t.Fatalf("run priority %d", prio)
		}
		queues[tid] = q
	}
	rows.Close()
	if queues[r1.ID] != QueueFetch || queues[r2.ID] != QueueFetch || queues[i1.ID] != QueueFetch || len(queues) != 3 {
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

func TestLaunchRunPlatformsBackfillAndValidation(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	r1 := e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	e.target(t, model.Instagram, model.KindIGAccount, "toitbeerco")
	r2 := e.target(t, model.Reddit, model.KindQuery, "meghana")

	// Only the Reddit targets run when the button asks for Reddit.
	_, res, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerManual,
		Platforms: []model.Platform{model.Reddit}, TargetIDs: []int64{r1.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Enqueued != 1 {
		t.Fatalf("reddit only %+v", res)
	}

	// Backfill runs get the backfill priority.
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

	for _, bad := range []string{"cron", "schedule", ""} {
		if _, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: bad}); !errors.Is(err, ErrNoTrigger) {
			t.Fatalf("trigger %q: %v", bad, err)
		}
	}
}
