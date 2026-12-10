package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type Run struct {
	ID             int64           `json:"id"`
	Trigger        string          `json:"trigger"`
	UserPrompt     *string         `json:"user_prompt"`
	Plan           json.RawMessage `json:"plan"`
	PlanHash       *string         `json:"plan_hash"`
	Estimates      json.RawMessage `json:"estimates"`
	LLMCapUSD      *float64        `json:"llm_cap_usd"`
	LLMReservedUSD float64         `json:"llm_reserved_usd"`
	LLMSpentUSD    float64         `json:"llm_spent_usd"`
	Status         string          `json:"status"`
	Stats          json.RawMessage `json:"stats"`
	CreatedAt      time.Time       `json:"created_at"`
	ApprovedAt     *time.Time      `json:"approved_at"`
	StartedAt      *time.Time      `json:"started_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
}

const runCols = `id, trigger, user_prompt, plan, plan_hash, estimates, llm_cap_usd::float8, llm_reserved_usd::float8,
	llm_spent_usd::float8, status, stats, created_at, approved_at, started_at, finished_at`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Trigger, &r.UserPrompt, &r.Plan, &r.PlanHash, &r.Estimates, &r.LLMCapUSD,
		&r.LLMReservedUSD, &r.LLMSpentUSD, &r.Status, &r.Stats, &r.CreatedAt, &r.ApprovedAt, &r.StartedAt, &r.FinishedAt)
	return r, err
}

type NewRun struct {
	Trigger    string
	UserPrompt *string
	Plan       any // marshalled to jsonb when non-nil
	PlanHash   *string
	Estimates  any
	LLMCapUSD  *float64
	Status     string // default 'queued'; prompt runs start as 'draft'
}

func CreateRun(ctx context.Context, q DBTX, n NewRun) (Run, error) {
	var planJSON, estJSON []byte
	var err error
	if n.Plan != nil {
		if planJSON, err = json.Marshal(n.Plan); err != nil {
			return Run{}, err
		}
	}
	if n.Estimates == nil {
		n.Estimates = map[string]any{}
	}
	if estJSON, err = json.Marshal(n.Estimates); err != nil {
		return Run{}, err
	}
	if n.Status == "" {
		n.Status = "queued"
	}
	r, err := scanRun(q.QueryRow(ctx, `
		INSERT INTO crawl_runs (trigger, user_prompt, plan, plan_hash, estimates, llm_cap_usd, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING `+runCols, n.Trigger, n.UserPrompt, planJSON, n.PlanHash, estJSON, n.LLMCapUSD, n.Status))
	if err != nil {
		return r, fmt.Errorf("create run: %w", err)
	}
	return r, nil
}

func GetRun(ctx context.Context, q DBTX, id int64) (Run, error) {
	r, err := scanRun(q.QueryRow(ctx, `SELECT `+runCols+` FROM crawl_runs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// ListRuns returns runs newest first; beforeID > 0 pages backwards.
func ListRuns(ctx context.Context, q DBTX, limit int, beforeID int64) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := q.Query(ctx, `SELECT `+runCols+` FROM crawl_runs
		WHERE ($1::bigint <= 0 OR id < $1) ORDER BY id DESC LIMIT $2`, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRunStatus moves a run to status, stamping started_at / finished_at.
func SetRunStatus(ctx context.Context, q DBTX, id int64, status string) error {
	_, err := q.Exec(ctx, `
		UPDATE crawl_runs SET status = $2,
		    started_at  = CASE WHEN $2 = 'running' THEN COALESCE(started_at, now()) ELSE started_at END,
		    finished_at = CASE WHEN $2 IN ('succeeded','partial','failed','cancelled') THEN now() ELSE finished_at END
		WHERE id = $1`, id, status)
	return err
}

// LastRunAt returns the newest created_at among runs with the given triggers.
func LastRunAt(ctx context.Context, q DBTX, triggers ...string) (*time.Time, error) {
	var t *time.Time
	err := q.QueryRow(ctx, `SELECT max(created_at) FROM crawl_runs WHERE trigger = ANY($1)`, triggers).Scan(&t)
	return t, err
}

type CrawlJob struct {
	ID           int64      `json:"id"`
	RunID        int64      `json:"run_id"`
	TargetID     int64      `json:"target_id"`
	RiverJobID   *int64     `json:"river_job_id"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	ItemsNew     int        `json:"items_new"`
	ItemsUpdated int        `json:"items_updated"`
	QuotaUsed    int        `json:"quota_used"`
	Error        *string    `json:"error"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

const crawlJobCols = `id, run_id, target_id, river_job_id, status, attempts, items_new, items_updated, quota_used,
	error, created_at, started_at, finished_at`

func scanCrawlJob(row pgx.Row) (CrawlJob, error) {
	var j CrawlJob
	err := row.Scan(&j.ID, &j.RunID, &j.TargetID, &j.RiverJobID, &j.Status, &j.Attempts, &j.ItemsNew,
		&j.ItemsUpdated, &j.QuotaUsed, &j.Error, &j.CreatedAt, &j.StartedAt, &j.FinishedAt)
	return j, err
}

// EnsureCrawlJob creates the (run, target) job row or returns the existing one.
func EnsureCrawlJob(ctx context.Context, q DBTX, runID, targetID int64) (CrawlJob, error) {
	j, err := scanCrawlJob(q.QueryRow(ctx, `
		INSERT INTO crawl_jobs (run_id, target_id) VALUES ($1, $2)
		ON CONFLICT ON CONSTRAINT crawl_jobs_run_target_uq DO UPDATE SET run_id = EXCLUDED.run_id
		RETURNING `+crawlJobCols, runID, targetID))
	if err != nil {
		return j, fmt.Errorf("ensure crawl job: %w", err)
	}
	return j, nil
}

func SetCrawlJobRiverID(ctx context.Context, q DBTX, id, riverJobID int64) error {
	_, err := q.Exec(ctx, `UPDATE crawl_jobs SET river_job_id = $2 WHERE id = $1`, id, riverJobID)
	return err
}

func GetCrawlJob(ctx context.Context, q DBTX, id int64) (CrawlJob, error) {
	j, err := scanCrawlJob(q.QueryRow(ctx, `SELECT `+crawlJobCols+` FROM crawl_jobs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

func ListCrawlJobs(ctx context.Context, q DBTX, runID int64) ([]CrawlJob, error) {
	rows, err := q.Query(ctx, `SELECT `+crawlJobCols+` FROM crawl_jobs WHERE run_id = $1 ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrawlJob
	for rows.Next() {
		j, err := scanCrawlJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// CrawlJobUpdate changes a job's status and adds to its counters.
type CrawlJobUpdate struct {
	Status       string
	AddNew       int
	AddUpdated   int
	AddQuota     int
	Error        *string
	BumpAttempts bool
}

func UpdateCrawlJob(ctx context.Context, q DBTX, id int64, u CrawlJobUpdate) (CrawlJob, error) {
	j, err := scanCrawlJob(q.QueryRow(ctx, `
		UPDATE crawl_jobs SET
		    status        = COALESCE(NULLIF($2, ''), status),
		    items_new     = items_new + $3,
		    items_updated = items_updated + $4,
		    quota_used    = quota_used + $5,
		    error         = CASE WHEN $2 = 'succeeded' THEN NULL ELSE COALESCE($6, error) END,
		    attempts      = attempts + CASE WHEN $7 THEN 1 ELSE 0 END,
		    started_at    = CASE WHEN $2 = 'running' THEN COALESCE(started_at, now()) ELSE started_at END,
		    finished_at   = CASE WHEN $2 IN ('succeeded','failed','skipped','cancelled') THEN now() ELSE finished_at END
		WHERE id = $1
		RETURNING `+crawlJobCols, id, u.Status, u.AddNew, u.AddUpdated, u.AddQuota, u.Error, u.BumpAttempts))
	if errors.Is(err, pgx.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

// FinishRunIfDone closes a run once none of its jobs is queued, running or
// snoozed: succeeded if all succeeded or were skipped, failed if all failed,
// partial otherwise. It returns the final status, or "" if jobs remain.
func FinishRunIfDone(ctx context.Context, q DBTX, runID int64) (string, error) {
	var status *string
	err := q.QueryRow(ctx, `
		WITH c AS (
		    SELECT count(*) FILTER (WHERE status IN ('queued','running','snoozed')) AS open,
		           count(*) FILTER (WHERE status = 'failed') AS failed,
		           count(*) AS total
		    FROM crawl_jobs WHERE run_id = $1
		)
		UPDATE crawl_runs r SET
		    status = CASE WHEN c.failed = 0 THEN 'succeeded' WHEN c.failed = c.total THEN 'failed' ELSE 'partial' END,
		    finished_at = now(),
		    stats = r.stats || jsonb_build_object(
		        'jobs', c.total, 'jobs_failed', c.failed,
		        'items_new', (SELECT COALESCE(sum(items_new), 0) FROM crawl_jobs WHERE run_id = $1),
		        'items_updated', (SELECT COALESCE(sum(items_updated), 0) FROM crawl_jobs WHERE run_id = $1))
		FROM c
		WHERE r.id = $1 AND c.open = 0 AND c.total > 0 AND r.status IN ('queued','running')
		RETURNING r.status`, runID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return *status, nil
}
