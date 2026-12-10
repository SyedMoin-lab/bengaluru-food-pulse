package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// CreateDraftPromptRun inserts a prompt run in status 'draft' with its
// prompt id and sha, before the planner is called.
func CreateDraftPromptRun(ctx context.Context, q DBTX, userPrompt string, capUSD float64, promptID, promptSHA string) (Run, error) {
	r, err := scanRun(q.QueryRow(ctx, `
		INSERT INTO crawl_runs (trigger, user_prompt, llm_cap_usd, status, prompt_id, prompt_sha256)
		VALUES ('prompt', $1, $2, 'draft', $3, $4)
		RETURNING `+runCols, userPrompt, capUSD, promptID, promptSHA))
	if err != nil {
		return r, fmt.Errorf("create draft run: %w", err)
	}
	return r, nil
}

// SavePlan stores a validated plan, its hash and estimates on a draft run and
// merges stats.
func SavePlan(ctx context.Context, q DBTX, runID int64, plan any, planHash string, estimates any, stats any) (Run, error) {
	pb, err := json.Marshal(plan)
	if err != nil {
		return Run{}, err
	}
	eb, err := json.Marshal(estimates)
	if err != nil {
		return Run{}, err
	}
	sb, err := json.Marshal(stats)
	if err != nil {
		return Run{}, err
	}
	r, err := scanRun(q.QueryRow(ctx, `
		UPDATE crawl_runs SET plan = $2, plan_hash = $3, estimates = $4, stats = stats || $5::jsonb
		WHERE id = $1 RETURNING `+runCols, runID, pb, planHash, eb, sb))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// FailDraftRun marks a run failed and merges stats explaining why.
func FailDraftRun(ctx context.Context, q DBTX, runID int64, stats any) error {
	sb, err := json.Marshal(stats)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE crawl_runs SET status = 'failed', finished_at = now(), stats = stats || $2::jsonb WHERE id = $1`, runID, sb)
	return err
}

// LockedPromptRun is a run row locked FOR UPDATE with its stored plan text.
type LockedPromptRun struct {
	Run      Run
	PlanJSON []byte
}

// LockRunForApproval selects the run FOR UPDATE.
func LockRunForApproval(ctx context.Context, tx pgx.Tx, runID int64) (LockedPromptRun, error) {
	var l LockedPromptRun
	r, err := scanRun(tx.QueryRow(ctx, `SELECT `+runCols+` FROM crawl_runs WHERE id = $1 FOR UPDATE`, runID))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.Run = r
	l.PlanJSON = r.Plan
	return l, nil
}

// MarkApproved sets approved_at.
func MarkApproved(ctx context.Context, q DBTX, runID int64) error {
	_, err := q.Exec(ctx, `UPDATE crawl_runs SET approved_at = now() WHERE id = $1`, runID)
	return err
}
