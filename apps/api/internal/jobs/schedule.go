package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/riverqueue/river"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
)

// periodicJobs returns the scheduler's River periodic jobs:
//   - scheduled_run at every schedule slot (Mon/Wed/Fri 06:00 Asia/Kolkata),
//   - reddit_poll every schedule.reddit_poll_every (~20 minutes),
//   - youtube_refresh once a day (YouTube API data policy; runs even when
//     the schedule is disabled, because it only refreshes or deletes stored
//     YouTube data and never fetches new targets).
//
// The run-starting jobs respect schedule.enabled.
func periodicJobs(d *Deps) ([]*river.PeriodicJob, error) {
	out := []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return YouTubeRefreshArgs{}, nil },
			&river.PeriodicJobOpts{ID: "youtube_refresh", RunOnStart: true}),
	}
	enrich, err := enrichPeriodicJobs(d)
	if err != nil {
		return nil, fmt.Errorf("enrich periodic jobs: %w", err)
	}
	out = append(out, enrich...)
	s := d.Cfg.Schedule
	if !s.Enabled {
		return out, nil
	}
	spec, err := ParseSlotSpec(s)
	if err != nil {
		return nil, err
	}
	out = append(out, river.NewPeriodicJob(spec,
		func() (river.JobArgs, *river.InsertOpts) {
			return ScheduledRunArgs{}, &river.InsertOpts{Queue: QueueMaintenance, MaxAttempts: 3,
				UniqueOpts: river.UniqueOpts{ByPeriod: time.Hour}}
		},
		&river.PeriodicJobOpts{ID: "scheduled_run"}))
	if every := s.RedditPollEvery.Duration; every > 0 {
		if every < time.Minute {
			return nil, fmt.Errorf("schedule.reddit_poll_every must be at least 1m, got %s", every)
		}
		out = append(out, river.NewPeriodicJob(river.PeriodicInterval(every),
			func() (river.JobArgs, *river.InsertOpts) {
				return RedditPollArgs{}, &river.InsertOpts{Queue: QueueMaintenance, MaxAttempts: 1,
					UniqueOpts: river.UniqueOpts{ByPeriod: max(time.Minute, every/2)}}
			},
			&river.PeriodicJobOpts{ID: "reddit_poll"}))
	}
	return out, nil
}

// Startup runs once after the River client starts: if the newest full
// scheduled (or catch-up) run is older than the previous Mon/Wed/Fri slot, it
// launches a catch-up run through LaunchRun. Reddit poll runs do not count.
func Startup(ctx context.Context, client *Client, d *Deps) error {
	s := d.Cfg.Schedule
	if !s.Enabled || !s.CatchUpOnStart {
		return nil
	}
	spec, err := ParseSlotSpec(s)
	if err != nil {
		return err
	}
	now := time.Now()
	prev := spec.Previous(now)
	last, err := db.LastFullRunAt(ctx, d.Pool, model.TriggerSchedule, model.TriggerCatchup)
	if err != nil {
		return err
	}
	if !NeedsCatchUp(last, prev) {
		d.Log.Info("startup catch-up not needed", "previous_slot", prev, "last_scheduled_run", last)
		return nil
	}
	run, res, err := LaunchRun(ctx, client, d, LaunchOpts{Trigger: model.TriggerCatchup})
	if err != nil {
		return fmt.Errorf("catch-up run: %w", err)
	}
	d.Log.Info("startup catch-up run launched", "run_id", run.ID, "previous_slot", prev, "last_scheduled_run", last,
		"enqueued", res.Enqueued, "duplicates", res.Duplicates)
	return nil
}
