package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/events"
	"food-pulse/api/internal/model"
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

// PriorityFor maps a trigger to a River priority (1 = most urgent).
func PriorityFor(d *Deps, trigger string, backfill bool) int {
	switch {
	case backfill:
		return d.Cfg.Priorities.Backfill
	case trigger == model.TriggerPrompt:
		return d.Cfg.Priorities.Prompt
	default:
		return d.Cfg.Priorities.Schedule
	}
}

// StartRun is the single code path for scheduled, catch-up, manual and
// prompt runs. Inside tx it creates one crawl_jobs row per target and inserts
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
		return res, events.Publish(ctx, tx, events.Event{Type: events.TypeRunStatus, RunID: run.ID, Status: "succeeded",
			Data: map[string]any{"note": "no enabled targets"}})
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
		status := "queued"
		if r.UniqueSkippedAsDuplicate {
			status = "skipped"
		}
		if err := events.Publish(ctx, tx, events.Event{
			Type: events.TypeJobStatus, RunID: run.ID, JobID: p.crawlJob.ID, TargetID: p.target.ID,
			Platform: string(p.target.Platform), Status: status,
		}); err != nil {
			return res, err
		}
	}

	runStatus := "running"
	if res.Enqueued == 0 {
		runStatus = "succeeded"
	}
	if err := db.SetRunStatus(ctx, tx, run.ID, runStatus); err != nil {
		return res, err
	}
	err = events.Publish(ctx, tx, events.Event{Type: events.TypeRunStatus, RunID: run.ID, Status: runStatus,
		Data: map[string]any{"enqueued": res.Enqueued, "duplicates": res.Duplicates}})
	return res, err
}
