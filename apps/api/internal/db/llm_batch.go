package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// BatchPending is a llm_batch_pending row.
type BatchPending struct {
	ItemID     int64
	Version    int
	RunID      *int64
	JobID      *int64
	EnqueuedAt time.Time
	BatchID    *string
	CustomID   *string
	LedgerID   *int64
	Attempts   int
}

const pendingCols = `item_id, version, run_id, job_id, enqueued_at, batch_id, custom_id, ledger_id, attempts`

func scanPending(r pgx.CollectableRow) (BatchPending, error) {
	var p BatchPending
	err := r.Scan(&p.ItemID, &p.Version, &p.RunID, &p.JobID, &p.EnqueuedAt, &p.BatchID, &p.CustomID, &p.LedgerID, &p.Attempts)
	return p, err
}

// UnsentBatchPending lists rows not yet in a batch, oldest first.
func UnsentBatchPending(ctx context.Context, q DBTX, limit int) ([]BatchPending, error) {
	rows, err := q.Query(ctx, `SELECT `+pendingCols+` FROM llm_batch_pending WHERE batch_id IS NULL
		ORDER BY enqueued_at, item_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPending)
}

// PendingByCustomID finds the row of a batch result.
func PendingByCustomID(ctx context.Context, q DBTX, batchID, customID string) (BatchPending, error) {
	rows, err := q.Query(ctx, `SELECT `+pendingCols+` FROM llm_batch_pending WHERE batch_id = $1 AND custom_id = $2`,
		batchID, customID)
	if err != nil {
		return BatchPending{}, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPending)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// DeletePending removes an item version from the batch queue.
func DeletePending(ctx context.Context, q DBTX, itemID int64, version int) error {
	_, err := q.Exec(ctx, `DELETE FROM llm_batch_pending WHERE item_id = $1 AND version = $2`, itemID, version)
	return err
}

// RequeuePending puts a row back in the unsent queue (expired request).
func RequeuePending(ctx context.Context, q DBTX, itemID int64, version int) error {
	_, err := q.Exec(ctx, `UPDATE llm_batch_pending SET batch_id = NULL, custom_id = NULL, ledger_id = NULL,
		attempts = attempts + 1 WHERE item_id = $1 AND version = $2`, itemID, version)
	return err
}

// BatchSubmitted records a created batch and links its pending rows and
// ledger rows.
type BatchSubmitted struct {
	BatchID string
	Items   []BatchPending // with CustomID and LedgerID set
}

// RecordBatch inserts the llm_batches row and links pending + ledger rows.
func RecordBatch(ctx context.Context, tx pgx.Tx, b BatchSubmitted) error {
	if _, err := tx.Exec(ctx, `INSERT INTO llm_batches (id, request_count) VALUES ($1, $2)`, b.BatchID, len(b.Items)); err != nil {
		return fmt.Errorf("insert batch: %w", err)
	}
	for _, p := range b.Items {
		if _, err := tx.Exec(ctx, `UPDATE llm_batch_pending SET batch_id = $3, custom_id = $4, ledger_id = $5
			WHERE item_id = $1 AND version = $2`, p.ItemID, p.Version, b.BatchID, p.CustomID, p.LedgerID); err != nil {
			return err
		}
		if p.LedgerID != nil {
			if _, err := tx.Exec(ctx, `UPDATE llm_ledger SET batch_id = $2 WHERE id = $1`, *p.LedgerID, b.BatchID); err != nil {
				return err
			}
		}
	}
	return nil
}

// OpenBatches lists batches whose results are not applied yet.
func OpenBatches(ctx context.Context, q DBTX) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT id FROM llm_batches WHERE status IN ('in_progress','canceling','ended') ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// UpdateBatch stores polled counts and status.
func UpdateBatch(ctx context.Context, q DBTX, id, status string, succeeded, errored, canceled, expired int, endedAt *time.Time) error {
	_, err := q.Exec(ctx, `UPDATE llm_batches SET status = $2, succeeded = $3, errored = $4, canceled = $5, expired = $6,
		ended_at = COALESCE($7, ended_at), last_polled_at = now() WHERE id = $1`,
		id, status, succeeded, errored, canceled, expired, endedAt)
	return err
}

// MarkBatchApplied closes a batch after its results were applied.
func MarkBatchApplied(ctx context.Context, q DBTX, id string) error {
	_, err := q.Exec(ctx, `UPDATE llm_batches SET status = 'applied', applied_at = now(),
		ended_at = COALESCE(ended_at, now()) WHERE id = $1`, id)
	return err
}

// LeftoverPending returns rows of a batch that got no result line.
func LeftoverPending(ctx context.Context, q DBTX, batchID string) ([]BatchPending, error) {
	rows, err := q.Query(ctx, `SELECT `+pendingCols+` FROM llm_batch_pending WHERE batch_id = $1`, batchID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPending)
}
