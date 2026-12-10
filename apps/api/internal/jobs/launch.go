package jobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
)

// LaunchOpts describe a run to start.
type LaunchOpts struct {
	Trigger   string           // model.TriggerSchedule, TriggerManual, TriggerCatchup or TriggerPrompt
	TargetIDs []int64          // empty: every enabled target
	Platforms []model.Platform // empty: every platform
	MaxPages  int              // per-target override (0 = target budget)
	MaxItems  int              // per-target override (0 = target budget)
	DateFrom  *time.Time       // earliest publish time wanted (backfill / prompt)
	Backfill  bool             // priority 4 instead of the trigger's priority
	// RedditPoll marks a ~20-minute Reddit polling run (crawl_runs.purpose =
	// 'reddit_poll'); it implies Platforms = [reddit]. The startup catch-up
	// ignores these runs.
	RedditPoll bool
	UserPrompt *string // required by the schema for prompt runs
}

// ErrNoTrigger is returned for an empty or unknown trigger.
var ErrNoTrigger = errors.New("launch: trigger must be schedule, manual, catchup or prompt")

// LaunchRun is the one code path for every run: the Mon/Wed/Fri schedule,
// Reddit polling, the startup catch-up and (phase 3) "Run now". In ONE
// transaction it selects enabled targets, creates the crawl_runs row, marks
// its purpose and calls StartRun, which creates the crawl_jobs rows and
// inserts the fetch jobs (River uniqueness: one fetch per target per hour;
// repeats become skipped jobs).
func LaunchRun(ctx context.Context, client *Client, d *Deps, o LaunchOpts) (db.Run, StartRunResult, error) {
	var run db.Run
	var res StartRunResult
	switch o.Trigger {
	case model.TriggerSchedule, model.TriggerManual, model.TriggerCatchup:
	case model.TriggerPrompt:
		if o.UserPrompt == nil {
			return run, res, errors.New("launch: prompt runs need a user prompt")
		}
	default:
		return run, res, ErrNoTrigger
	}
	if client == nil {
		return run, res, errors.New("launch: nil River client")
	}
	platforms := o.Platforms
	purpose := db.PurposeFull
	if o.RedditPoll {
		platforms, purpose = []model.Platform{model.Reddit}, db.PurposeRedditPoll
	}
	err := pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		all, err := db.ListTargets(ctx, tx, db.TargetFilter{EnabledOnly: true, IDs: o.TargetIDs})
		if err != nil {
			return fmt.Errorf("list targets: %w", err)
		}
		var rts []RunTarget
		for _, t := range all {
			if len(platforms) > 0 && !slices.Contains(platforms, t.Platform) {
				continue
			}
			rts = append(rts, RunTarget{Target: t, MaxPages: o.MaxPages, MaxItems: o.MaxItems, DateFrom: o.DateFrom})
		}
		est := map[string]any{"targets": len(rts), "purpose": purpose}
		if o.DateFrom != nil {
			est["date_from"] = o.DateFrom.UTC().Format(time.RFC3339)
		}
		run, err = db.CreateRun(ctx, tx, db.NewRun{Trigger: o.Trigger, UserPrompt: o.UserPrompt, Estimates: est})
		if err != nil {
			return err
		}
		if err := db.SetRunPurpose(ctx, tx, run.ID, purpose); err != nil {
			return err
		}
		res, err = StartRun(ctx, tx, client, d, run, rts, o.Backfill)
		if err != nil {
			return err
		}
		run, err = db.GetRun(ctx, tx, run.ID)
		return err
	})
	if err != nil {
		return db.Run{}, StartRunResult{}, err
	}
	d.Log.Info("run launched", "run_id", run.ID, "trigger", o.Trigger, "purpose", purpose, "enqueued", res.Enqueued,
		"duplicates", res.Duplicates, "status", run.Status)
	return run, res, nil
}
