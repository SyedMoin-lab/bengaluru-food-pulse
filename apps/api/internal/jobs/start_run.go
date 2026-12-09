package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
)

// RunTarget is one target to fetch in a run, with optional per-run limits.
type RunTarget struct {
	Target   model.Target
	MaxPages int
	MaxItems int
	DateFrom *time.Time
}

// StartRunResult reports what was enqueued.
type StartRunResult struct {
	RunID      int64 `json:"run_id"`
	Enqueued   int   `json:"enqueued"`
	Duplicates int   `json:"duplicates"` // skipped: same target already fetched this hour
}

// PriorityFor maps a run to a River priority (1 = most urgent): follow-up
// work (comment trees, re-fetches) runs after the run's own targets.
func PriorityFor(d *Deps, _ string, backfill bool) int {
	if backfill {
		return d.Cfg.Priorities.Backfill
	}
	return d.Cfg.Priorities.Manual
}

// StartRun is the single code path for Run collection (button and CLI). Inside tx it creates one crawl_jobs row per target and inserts
// the River fetch jobs with InsertManyTx, so the run, its jobs and the queue
// entries commit or roll back together. Targets already fetched this clock
// hour are marked skipped (River uniqueness) instead of hanging as queued.
func StartRun(ctx context.Context, tx pgx.Tx, client *Client, d *Deps, run db.Run, targets []RunTarget, backfill bool) (StartRunResult, error) {
	res := StartRunResult{RunID: run.ID}
	priority := PriorityFor(d, run.Trigger, backfill)

	type pending struct {
		crawlJob db.CrawlJob
		target   model.Target
	}
	var params []river.InsertManyParams
	var pend []pending
	for _, rt := range targets {
		cj, err := db.EnsureCrawlJob(ctx, tx, run.ID, rt.Target.ID)
		if err != nil {
			return res, err
		}
		params = append(params, river.InsertManyParams{
			Args: FetchArgs{
				RunID:      run.ID,
				TargetID:   rt.Target.ID,
				CrawlJobID: cj.ID,
				Platform:   rt.Target.Platform,
				Trigger:    run.Trigger,
				MaxPages:   rt.MaxPages,
				MaxItems:   rt.MaxItems,
				DateFrom:   rt.DateFrom,
			},
			InsertOpts: FetchInsertOpts(rt.Target.Platform, priority),
		})
		pend = append(pend, pending{crawlJob: cj, target: rt.Target})
	}

	if len(params) == 0 {
		if err := db.SetRunStatus(ctx, tx, run.ID, "succeeded"); err != nil {
			return res, err
		}
		return res, nil
	}

	results, err := client.InsertManyTx(ctx, tx, params)
	if err != nil {
		return res, fmt.Errorf("enqueue fetch jobs: %w", err)
	}
	for i, r := range results {
		p := pend[i]
		if r.UniqueSkippedAsDuplicate {
			msg := fmt.Sprintf("skipped: target already queued or fetched this hour (river job %d)", r.Job.ID)
			if _, err := db.UpdateCrawlJob(ctx, tx, p.crawlJob.ID, db.CrawlJobUpdate{Status: "skipped", Error: &msg}); err != nil {
				return res, err
			}
			res.Duplicates++
		} else {
			if err := db.SetCrawlJobRiverID(ctx, tx, p.crawlJob.ID, r.Job.ID); err != nil {
				return res, err
			}
			res.Enqueued++
		}
	}

	runStatus := "running"
	if res.Enqueued == 0 {
		runStatus = "succeeded"
	}
	if err := db.SetRunStatus(ctx, tx, run.ID, runStatus); err != nil {
		return res, err
	}
	return res, nil
}
