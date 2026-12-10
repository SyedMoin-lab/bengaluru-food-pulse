package jobs

import (
	"context"
	"testing"
	"time"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

func TestStartupCatchUp(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	catchups := func() int {
		return e.count(t, `SELECT count(*) FROM crawl_runs WHERE trigger='catchup' AND purpose='full'`)
	}

	// Disabled schedule: nothing happens.
	e.d.Cfg.Schedule.Enabled = false
	if err := Startup(e.ctx, e.client, e.d); err != nil || catchups() != 0 {
		t.Fatalf("disabled: err %v catchups %d", err, catchups())
	}
	e.d.Cfg.Schedule.Enabled = true

	// A Reddit poll run does not count as a scheduled run.
	if _, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerSchedule, RedditPoll: true}); err != nil {
		t.Fatal(err)
	}
	// No full scheduled run yet: the previous slot was missed.
	if err := Startup(e.ctx, e.client, e.d); err != nil {
		t.Fatal(err)
	}
	if catchups() != 1 {
		t.Fatalf("catch-up runs %d, want 1", catchups())
	}
	// The catch-up run is newer than the previous slot: no second one.
	if err := Startup(e.ctx, e.client, e.d); err != nil {
		t.Fatal(err)
	}
	if catchups() != 1 {
		t.Fatalf("catch-up runs %d after restart, want 1", catchups())
	}
	// CatchUpOnStart=false disables it.
	if _, err := e.d.Pool.Exec(e.ctx, `UPDATE crawl_runs SET created_at = created_at - interval '8 days'`); err != nil {
		t.Fatal(err)
	}
	e.d.Cfg.Schedule.CatchUpOnStart = false
	if err := Startup(e.ctx, e.client, e.d); err != nil || catchups() != 1 {
		t.Fatalf("catch_up_on_start=false: err %v catchups %d", err, catchups())
	}
}

func TestScheduledRunWorker(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
	w := &scheduledRunWorker{d: e.d, client: e.client}
	if err := w.Work(e.ctx, job(ScheduledRunArgs{}, 1, 3)); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM crawl_runs WHERE trigger='schedule' AND purpose='full'`); n != 1 {
		t.Fatalf("scheduled runs %d", n)
	}
	if last, _ := db.LastFullRunAt(e.ctx, e.d.Pool, model.TriggerSchedule, model.TriggerCatchup); last == nil {
		t.Fatal("LastFullRunAt did not see the scheduled run")
	}
}

func TestPollRedditSpreadsTargetsAndRespectsLimits(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	var want []int64
	for _, s := range []string{"bangalore", "hyderabad", "chennai"} {
		want = append(want, e.target(t, model.Reddit, model.KindSubreddit, s).ID)
	}
	e.target(t, model.YouTube, model.KindQuery, "dosa")

	seen := map[int64]int{}
	launches := 0
	for range 5 {
		run, _, launched, err := PollReddit(e.ctx, e.client, e.d, e.col, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if !launched {
			break
		}
		launches++
		jobs, _ := db.ListCrawlJobs(e.ctx, e.d.Pool, run.ID)
		for _, j := range jobs {
			seen[j.TargetID]++
		}
	}
	if len(seen) != 3 {
		t.Fatalf("polled targets %v", seen)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("target %d polled %d times in one hour", id, n)
		}
	}
	if launches < 1 || launches > 3 {
		t.Fatalf("launches %d", launches)
	}
	if n := e.count(t, `SELECT count(*) FROM crawl_runs WHERE purpose='reddit_poll'`); n != launches {
		t.Fatalf("poll runs %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM crawl_jobs j JOIN targets t ON t.id=j.target_id WHERE t.platform <> 'reddit'`); n != 0 {
		t.Fatal("poll fetched a non-reddit target")
	}
}

func TestPollRedditSkipsWhenBlocked(t *testing.T) {
	ctx := context.Background()
	t.Run("daily cap", func(t *testing.T) {
		e := newEnv(t, connectors.Registry{})
		e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
		if _, err := db.AddQuota(ctx, e.d.Pool, e.d.Cfg.Day(time.Now()), "reddit", db.MetricRequests, int64(e.d.Cfg.ArcticShift.DailyCap), 0); err != nil {
			t.Fatal(err)
		}
		if _, _, launched, err := PollReddit(e.ctx, e.client, e.d, e.col, time.Now()); err != nil || launched {
			t.Fatalf("launched=%v err=%v at the daily cap", launched, err)
		}
	})
	t.Run("breaker open", func(t *testing.T) {
		e := newEnv(t, connectors.Registry{})
		e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
		g := e.col.gates[model.Reddit]
		var err error
		for range 3 {
			err = g.Failure(ctx, "HTTP 503", 0)
		}
		if _, ok := ratelimit.AsBlocked(err); !ok {
			t.Fatalf("breaker did not open: %v", err)
		}
		if _, _, launched, err := PollReddit(e.ctx, e.client, e.d, e.col, time.Now()); err != nil || launched {
			t.Fatalf("launched=%v err=%v with breaker open", launched, err)
		}
		if n := e.count(t, `SELECT count(*) FROM crawl_runs`); n != 0 {
			t.Fatal("run created while the breaker is open")
		}
	})
	t.Run("schedule disabled", func(t *testing.T) {
		e := newEnv(t, connectors.Registry{})
		e.target(t, model.Reddit, model.KindSubreddit, "bangalore")
		e.d.Cfg.Schedule.Enabled = false
		w := &redditPollWorker{d: e.d, col: e.col, client: e.client}
		if err := w.Work(e.ctx, job(RedditPollArgs{}, 1, 1)); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM crawl_runs`); n != 0 {
			t.Fatal("poll ran with the schedule disabled")
		}
	})
}
