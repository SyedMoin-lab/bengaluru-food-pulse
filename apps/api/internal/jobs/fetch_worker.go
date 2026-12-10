package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/events"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

// Snooze bounds.
const (
	maxSnooze     = 24 * time.Hour
	blockedSnooze = 5 * time.Minute // jobs.ErrBlocked without a time
	fetchTimeout  = 30 * time.Minute
)

// fetchWorker runs kind "fetch_target" (FetchArgs) on the fetch_* queues.
type fetchWorker struct {
	river.WorkerDefaults[FetchArgs]
	d   *Deps
	col *collectDeps
	// client is set by tests; nil means the River client from the work context.
	client *Client
}

// Timeout allows the Reddit pacing (3-5s per request) and inline holds.
func (w *fetchWorker) Timeout(*river.Job[FetchArgs]) time.Duration { return fetchTimeout }

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func knownFunc(d *Deps, p model.Platform) connectors.KnownFunc {
	return func(ctx context.Context, ids []string) (map[string]bool, error) {
		return db.KnownExternalIDs(ctx, d.Pool, string(p), ids)
	}
}

// Work: mark running -> load target and cursor -> connector.Fetch -> one
// transaction (snapshots, items, item_sources, cursor, process jobs, crawl job
// counters, events) -> finish the run if this was its last open job.
// Blocked states snooze; permanent errors fail without retries; other errors
// retry and fail the crawl job on the final attempt.
func (w *fetchWorker) Work(ctx context.Context, job *river.Job[FetchArgs]) error {
	a := job.Args
	d := w.d
	log := d.Log.With("run_id", a.RunID, "job_id", a.CrawlJobID, "river_job_id", job.ID, "platform", string(a.Platform),
		"target_id", a.TargetID)
	client, err := workerClient(ctx, w.client)
	if err != nil {
		return err
	}

	cj, err := db.GetCrawlJob(ctx, d.Pool, a.CrawlJobID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return river.JobCancel(fmt.Errorf("crawl job %d not found", a.CrawlJobID))
		}
		return err
	}
	switch cj.Status {
	case "cancelled":
		return river.JobCancel(errors.New("crawl job was cancelled"))
	case "succeeded", "skipped", "failed":
		log.Info("crawl job already finished; nothing to do", "status", cj.Status)
		return nil
	}

	t, err := db.GetTarget(ctx, d.Pool, a.TargetID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			err = fmt.Errorf("target %d not found", a.TargetID)
			w.terminal(ctx, a, model.Target{ID: a.TargetID, Platform: a.Platform}, "failed", err, 0, log)
			return river.JobCancel(err)
		}
		return err
	}
	log = log.With("target", t.Value, "kind", t.Kind)

	if err := w.setStatus(ctx, a, t, "running", "", 0, true, nil); err != nil {
		return err
	}

	conn, ok := w.col.reg[t.Platform]
	if !ok {
		err := w.col.notConfigured(t.Platform)
		log.Error("connector not configured", "err", err)
		w.terminal(ctx, a, t, "failed", err, 0, log)
		return river.JobCancel(err)
	}
	if d.Cfg.Env.AuthorHashSalt == "" {
		w.terminal(ctx, a, t, "failed", errNoSalt, 0, log)
		return river.JobCancel(errNoSalt)
	}
	cur, err := db.GetCursor(ctx, d.Pool, t.ID)
	if err != nil {
		return err
	}
	budget := connectors.Budget{
		MaxPages: firstPositive(a.MaxPages, t.BudgetPages),
		MaxItems: firstPositive(a.MaxItems, t.BudgetItems),
		DateFrom: a.DateFrom,
		Known:    knownFunc(d, t.Platform),
		Log:      log,
	}
	started := time.Now()
	log.Info("fetch started", "max_pages", budget.MaxPages, "max_items", budget.MaxItems, "watermark", cur.WatermarkTS,
		"attempt", job.Attempt)
	res, ferr := conn.Fetch(ctx, t, cur, budget)
	if ferr != nil {
		return w.fetchError(ctx, job, t, res, ferr, log)
	}

	var out persistOutput
	err = pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		var err error
		out, err = persistBatch(ctx, tx, client, d, persistInput{
			Platform: t.Platform, Result: res, RunID: &a.RunID, JobID: &a.CrawlJobID,
			FollowUps: followUpsFor(d, t.Platform, a.RunID, time.Now()),
		})
		if err != nil {
			return err
		}
		next := res.Next
		next.TargetID = t.ID
		if err := db.SaveCursor(ctx, tx, next, &a.RunID); err != nil {
			return err
		}
		if _, err := db.UpdateCrawlJob(ctx, tx, a.CrawlJobID, db.CrawlJobUpdate{
			Status: "succeeded", AddNew: out.New, AddUpdated: out.Updated, AddQuota: res.Requests,
		}); err != nil {
			return err
		}
		base := events.Event{RunID: a.RunID, JobID: a.CrawlJobID, TargetID: t.ID, Platform: string(t.Platform),
			ItemsNew: out.New, ItemsUpdated: out.Updated, QuotaUsed: res.Requests}
		ev := base
		ev.Type, ev.Status = events.TypeJobStatus, "succeeded"
		ev.Data = map[string]any{"pages": res.Pages, "items": len(res.Items), "done": res.Done,
			"process_jobs": out.ProcessJobs, "follow_up_jobs": out.FollowUpJobs}
		if err := events.Publish(ctx, tx, ev); err != nil {
			return err
		}
		ev = base
		ev.Type = events.TypeCounters
		return events.Publish(ctx, tx, ev)
	})
	if err != nil {
		// Nothing committed: no items, no cursor move.
		return w.fetchError(ctx, job, t, res, fmt.Errorf("store fetch result: %w", err), log)
	}
	log.Info("fetch done", "pages", res.Pages, "requests", res.Requests, "units", res.Units, "items", len(res.Items),
		"new", out.New, "updated", out.Updated, "process_jobs", out.ProcessJobs, "follow_up_jobs", out.FollowUpJobs,
		"caught_up", res.Done, "watermark", res.Next.WatermarkTS, "took", time.Since(started).Round(time.Millisecond))
	w.finishRun(ctx, a.RunID, log)
	return nil
}

// fetchError maps a failed fetch (or failed commit) to the job outcome.
func (w *fetchWorker) fetchError(ctx context.Context, job *river.Job[FetchArgs], t model.Target, res model.FetchResult, err error, log *slog.Logger) error {
	a := job.Args
	if blk, ok := ratelimit.AsBlocked(err); ok {
		wait := min(blk.Wait(time.Now()), maxSnooze)
		log.Warn("fetch blocked; snoozing", "until", blk.Until, "kind", blk.Kind, "reason", blk.Reason, "snooze", wait)
		data := map[string]any{"until": blk.Until, "kind": blk.Kind, "reason": blk.Reason}
		if serr := w.setStatus(ctx, a, t, "snoozed", blk.Error(), res.Requests, false, data); serr != nil {
			log.Error("mark snoozed", "err", serr)
		}
		return river.JobSnooze(wait)
	}
	if errors.Is(err, ErrBlocked) {
		if serr := w.setStatus(ctx, a, t, "snoozed", err.Error(), res.Requests, false, nil); serr != nil {
			log.Error("mark snoozed", "err", serr)
		}
		return river.JobSnooze(blockedSnooze)
	}
	var skip *connectors.SkipError
	if errors.As(err, &skip) {
		log.Info("fetch skipped", "reason", skip.Reason)
		w.terminal(ctx, a, t, "skipped", err, res.Requests, log)
		return nil
	}
	if errors.Is(err, connectors.ErrNotConfigured) || connectors.IsPermanent(err) {
		log.Error("fetch failed permanently", "err", err)
		w.terminal(ctx, a, t, "failed", err, res.Requests, log)
		return river.JobCancel(err)
	}
	if ctx.Err() != nil {
		// Shutdown or job timeout: River retries it.
		_ = w.setStatus(context.WithoutCancel(ctx), a, t, "queued", err.Error(), res.Requests, false, nil)
		return err
	}
	if job.Attempt >= job.MaxAttempts {
		log.Error("fetch failed on final attempt", "attempt", job.Attempt, "err", err)
		w.terminal(ctx, a, t, "failed", err, res.Requests, log)
		return err
	}
	log.Warn("fetch failed; River will retry", "attempt", job.Attempt, "max_attempts", job.MaxAttempts, "err", err)
	if serr := w.setStatus(ctx, a, t, "queued", err.Error(), res.Requests, false, map[string]any{"retrying": true}); serr != nil {
		log.Error("mark retrying", "err", serr)
	}
	return err
}

// setStatus updates the crawl job and publishes job_status in one transaction.
func (w *fetchWorker) setStatus(ctx context.Context, a FetchArgs, t model.Target, status, errMsg string, quota int, bump bool, data map[string]any) error {
	return pgx.BeginFunc(ctx, w.d.Pool, func(tx pgx.Tx) error {
		u := db.CrawlJobUpdate{Status: status, AddQuota: quota, BumpAttempts: bump}
		if errMsg != "" {
			u.Error = &errMsg
		}
		if _, err := db.UpdateCrawlJob(ctx, tx, a.CrawlJobID, u); err != nil {
			return err
		}
		return events.Publish(ctx, tx, events.Event{Type: events.TypeJobStatus, RunID: a.RunID, JobID: a.CrawlJobID,
			TargetID: t.ID, Platform: string(t.Platform), Status: status, Error: errMsg, QuotaUsed: quota, Data: data})
	})
}

// terminal records a final crawl job state and closes the run if done.
func (w *fetchWorker) terminal(ctx context.Context, a FetchArgs, t model.Target, status string, err error, quota int, log *slog.Logger) {
	ctx = context.WithoutCancel(ctx)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if serr := w.setStatus(ctx, a, t, status, msg, quota, false, nil); serr != nil {
		log.Error("record crawl job state", "status", status, "err", serr)
		return
	}
	w.finishRun(ctx, a.RunID, log)
}

func (w *fetchWorker) finishRun(ctx context.Context, runID int64, log *slog.Logger) {
	if err := finishRun(context.WithoutCancel(ctx), w.d, runID); err != nil {
		log.Error("finish run", "err", err)
	}
}

// finishRun closes a run once no job is open and publishes run_status.
func finishRun(ctx context.Context, d *Deps, runID int64) error {
	return pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		status, err := db.FinishRunIfDone(ctx, tx, runID)
		if err != nil || status == "" {
			return err
		}
		d.Log.Info("run finished", "run_id", runID, "status", status)
		return events.Publish(ctx, tx, events.Event{Type: events.TypeRunStatus, RunID: runID, Status: status})
	})
}
