package jobs

import (
	"context"
	"time"

	"github.com/riverqueue/river"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
)

// ScheduledRunArgs is inserted by the periodic schedule at each slot; its
// worker starts a full run through LaunchRun.
type ScheduledRunArgs struct{}

func (ScheduledRunArgs) Kind() string { return "scheduled_run" }

type scheduledRunWorker struct {
	river.WorkerDefaults[ScheduledRunArgs]
	d      *Deps
	client *Client // set by tests; nil = from the work context
}

func (w *scheduledRunWorker) Work(ctx context.Context, job *river.Job[ScheduledRunArgs]) error {
	if !w.d.Cfg.Schedule.Enabled {
		return nil
	}
	client, err := workerClient(ctx, w.client)
	if err != nil {
		return err
	}
	_, _, err = LaunchRun(ctx, client, w.d, LaunchOpts{Trigger: model.TriggerSchedule})
	return err
}

// RedditPollArgs is inserted about every 20 minutes; its worker launches a
// Reddit-only poll run within the daily request cap.
type RedditPollArgs struct{}

func (RedditPollArgs) Kind() string { return "reddit_poll" }

type redditPollWorker struct {
	river.WorkerDefaults[RedditPollArgs]
	d      *Deps
	col    *collectDeps
	client *Client // set by tests; nil = from the work context
}

func (w *redditPollWorker) Work(ctx context.Context, job *river.Job[RedditPollArgs]) error {
	if !w.d.Cfg.Schedule.Enabled {
		return nil
	}
	client, err := workerClient(ctx, w.client)
	if err != nil {
		return err
	}
	_, _, launched, err := PollReddit(ctx, client, w.d, w.col, time.Now())
	if err != nil {
		return err
	}
	if !launched {
		w.d.Log.Debug("reddit poll: nothing launched", "river_job_id", job.ID)
	}
	return nil
}

// PollReddit launches one Reddit poll run at `now`. Fetch jobs are unique per
// target per UTC clock hour, so each poll takes only targets with no live or
// successful job this hour, least recently fetched first, and spreads them
// over the polls left in the hour. It launches nothing when the Reddit
// breaker blocks or the daily request cap is used up.
func PollReddit(ctx context.Context, client *Client, d *Deps, col *collectDeps, now time.Time) (db.Run, StartRunResult, bool, error) {
	log := d.Log.With("platform", string(model.Reddit), "job_kind", "reddit_poll")
	if g := col.gates[model.Reddit]; g != nil {
		b, err := g.Breaker(ctx)
		if err != nil {
			return db.Run{}, StartRunResult{}, false, err
		}
		if (b.State == db.BreakerOpen || b.State == db.BreakerStopped) && b.PausedUntil != nil && now.Before(*b.PausedUntil) {
			log.Info("reddit poll skipped: breaker", "state", b.State, "until", b.PausedUntil)
			return db.Run{}, StartRunResult{}, false, nil
		}
		used, err := g.Used(ctx, db.MetricRequests)
		if err != nil {
			return db.Run{}, StartRunResult{}, false, err
		}
		if used >= int64(d.Cfg.ArcticShift.DailyCap) {
			log.Info("reddit poll skipped: daily request cap reached", "used", used, "cap", d.Cfg.ArcticShift.DailyCap)
			return db.Run{}, StartRunResult{}, false, nil
		}
	}
	hourStart := now.UTC().Truncate(time.Hour)
	cands, err := db.RedditPollCandidates(ctx, d.Pool, hourStart)
	if err != nil {
		return db.Run{}, StartRunResult{}, false, err
	}
	if len(cands) == 0 {
		log.Debug("reddit poll: every target already fetched this hour")
		return db.Run{}, StartRunResult{}, false, nil
	}
	every := d.Cfg.Schedule.RedditPollEvery.Duration
	if every <= 0 {
		every = 20 * time.Minute
	}
	left := hourStart.Add(time.Hour).Sub(now)
	polls := max(1, int((left+every-1)/every))
	take := (len(cands) + polls - 1) / polls
	run, res, err := LaunchRun(ctx, client, d, LaunchOpts{Trigger: model.TriggerSchedule, RedditPoll: true, TargetIDs: cands[:take]})
	if err != nil {
		return run, res, false, err
	}
	log.Info("reddit poll run launched", "run_id", run.ID, "targets", take, "candidates", len(cands), "polls_left_this_hour", polls)
	return run, res, true, nil
}
