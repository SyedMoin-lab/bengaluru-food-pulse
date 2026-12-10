package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrBudget is returned by ReserveLLM when the guarded update matched no
// row: the daily cap (or the run cap) would be exceeded.
var ErrBudget = errors.New("llm budget: reservation exceeds cap")

// ModelPrice is a model_prices row (USD per million tokens).
type ModelPrice struct {
	Model                 string
	InputPerMTok          float64
	OutputPerMTok         float64
	CacheWritePerMTok     float64
	CacheReadPerMTok      float64
	BatchDiscount         float64 // 0.5 = 50% off
	LongContextThreshold  int     // 0 = none
	LongContextMultiplier float64 // 1 = none
}

// GetModelPrice loads the prices of model (ErrNotFound if unknown).
func GetModelPrice(ctx context.Context, q DBTX, model string) (ModelPrice, error) {
	var p ModelPrice
	err := q.QueryRow(ctx, `
		SELECT model, input_per_mtok::float8, output_per_mtok::float8, cache_write_per_mtok::float8,
		       cache_read_per_mtok::float8, batch_discount::float8, COALESCE(long_context_threshold, 0),
		       long_context_multiplier::float8
		FROM model_prices WHERE model = $1`, model).
		Scan(&p.Model, &p.InputPerMTok, &p.OutputPerMTok, &p.CacheWritePerMTok, &p.CacheReadPerMTok,
			&p.BatchDiscount, &p.LongContextThreshold, &p.LongContextMultiplier)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, fmt.Errorf("load model price %s: %w", model, err)
	}
	return p, nil
}

// LLMReservation is one budget reservation request.
type LLMReservation struct {
	Day           time.Time // Asia/Kolkata day (date part used)
	DayCapUSD     float64
	EstimateUSD   float64
	RunID         *int64
	JobID         *int64
	Model         string
	Purpose       string
	BatchID       *string
	BatchCustomID *string
}

// ReserveLLM reserves EstimateUSD in tx: it upserts the day row (cap from
// config), applies the guarded day update and, when the run has a cap, the
// guarded run update, then inserts the ledger row. ErrBudget when either
// guarded update matched no row; the caller must roll back.
func ReserveLLM(ctx context.Context, tx pgx.Tx, r LLMReservation) (int64, error) {
	day := r.Day.Format("2006-01-02")
	if _, err := tx.Exec(ctx, `
		INSERT INTO llm_budget_day (day, cap_usd) VALUES ($1::date, $2::numeric)
		ON CONFLICT (day) DO UPDATE SET cap_usd = EXCLUDED.cap_usd
		WHERE llm_budget_day.cap_usd IS DISTINCT FROM EXCLUDED.cap_usd`, day, r.DayCapUSD); err != nil {
		return 0, fmt.Errorf("upsert budget day: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE llm_budget_day SET reserved_usd = reserved_usd + $2::numeric
		WHERE day = $1::date AND spent_usd + reserved_usd + $2::numeric <= cap_usd`, day, r.EstimateUSD)
	if err != nil {
		return 0, fmt.Errorf("reserve day budget: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrBudget
	}
	if r.RunID != nil {
		tag, err := tx.Exec(ctx, `
			UPDATE crawl_runs SET llm_reserved_usd = llm_reserved_usd + $2::numeric
			WHERE id = $1 AND (llm_cap_usd IS NULL OR llm_spent_usd + llm_reserved_usd + $2::numeric <= llm_cap_usd)`,
			*r.RunID, r.EstimateUSD)
		if err != nil {
			return 0, fmt.Errorf("reserve run budget: %w", err)
		}
		if tag.RowsAffected() == 0 {
			// Either the run is over its cap or it does not exist; a missing
			// run must not block the call, so check which.
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM crawl_runs WHERE id = $1)`, *r.RunID).Scan(&exists); err != nil {
				return 0, err
			}
			if exists {
				return 0, ErrBudget
			}
			r.RunID = nil
		}
	}
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO llm_ledger (day, run_id, job_id, model, purpose, status, reserved_usd, batch_id, batch_custom_id)
		VALUES ($1::date, $2, $3, $4, $5, 'reserved', $6::numeric, $7, $8) RETURNING id`,
		day, r.RunID, r.JobID, r.Model, r.Purpose, r.EstimateUSD, r.BatchID, r.BatchCustomID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert ledger: %w", err)
	}
	return id, nil
}

// LLMSettlement is the actual cost of a reserved call.
type LLMSettlement struct {
	LedgerID         int64
	ActualUSD        float64
	InputTokens      int
	OutputTokens     int
	CacheWriteTokens int
	CacheReadTokens  int
	RequestID        string
}

// ledgerRow locks a ledger row and returns what release/settle need.
func lockLedger(ctx context.Context, tx pgx.Tx, id int64) (status, day string, runID *int64, reserved float64, err error) {
	err = tx.QueryRow(ctx, `
		SELECT status, day::text, run_id, reserved_usd::float8 FROM llm_ledger WHERE id = $1 FOR UPDATE`, id).
		Scan(&status, &day, &runID, &reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// giveBack subtracts reserved from the day (and run) reservation and adds
// spent to the spent columns.
func giveBack(ctx context.Context, tx pgx.Tx, day string, runID *int64, reserved, spent float64) error {
	if _, err := tx.Exec(ctx, `
		UPDATE llm_budget_day SET reserved_usd = GREATEST(reserved_usd - $2::numeric, 0),
		                          spent_usd = spent_usd + $3::numeric
		WHERE day = $1::date`, day, reserved, spent); err != nil {
		return fmt.Errorf("settle day: %w", err)
	}
	if runID != nil {
		if _, err := tx.Exec(ctx, `
			UPDATE crawl_runs SET llm_reserved_usd = GREATEST(llm_reserved_usd - $2::numeric, 0),
			                      llm_spent_usd = llm_spent_usd + $3::numeric
			WHERE id = $1`, *runID, reserved, spent); err != nil {
			return fmt.Errorf("settle run: %w", err)
		}
	}
	return nil
}

// SettleLLM records the actual cost: status settled, reserved moved to
// spent on the day and run rows. A reservation the sweeper already expired
// adds its actual cost to spent only (its reserve was already given back).
// Settling twice is a no-op.
func SettleLLM(ctx context.Context, tx pgx.Tx, s LLMSettlement) error {
	status, day, runID, reserved, err := lockLedger(ctx, tx, s.LedgerID)
	if err != nil {
		return err
	}
	switch status {
	case "settled":
		return nil
	case "reserved":
	default: // expired / released: the reservation was already returned
		reserved = 0
	}
	if err := giveBack(ctx, tx, day, runID, reserved, s.ActualUSD); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE llm_ledger SET status = 'settled', actual_usd = $2::numeric, input_tokens = $3, output_tokens = $4,
		       cache_write_tokens = $5, cache_read_tokens = $6, request_id = NULLIF($7, ''), settled_at = now()
		WHERE id = $1`, s.LedgerID, s.ActualUSD, s.InputTokens, s.OutputTokens, s.CacheWriteTokens,
		s.CacheReadTokens, s.RequestID)
	return err
}

// ReleaseLLM gives a reservation back (status released, actual 0) when the
// call failed before anything was billed. Only 'reserved' rows change.
func ReleaseLLM(ctx context.Context, tx pgx.Tx, ledgerID int64, reason string) error {
	return endReservation(ctx, tx, ledgerID, "released", reason)
}

// ExpireLLM marks a stale reservation expired and gives it back (sweeper).
func ExpireLLM(ctx context.Context, tx pgx.Tx, ledgerID int64, reason string) error {
	return endReservation(ctx, tx, ledgerID, "expired", reason)
}

func endReservation(ctx context.Context, tx pgx.Tx, ledgerID int64, status, reason string) error {
	cur, day, runID, reserved, err := lockLedger(ctx, tx, ledgerID)
	if err != nil {
		return err
	}
	if cur != "reserved" {
		return nil
	}
	if err := giveBack(ctx, tx, day, runID, reserved, 0); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE llm_ledger SET status = $2, actual_usd = 0, error = NULLIF($3, ''), settled_at = now()
		WHERE id = $1`, ledgerID, status, reason)
	return err
}

// SetLedgerBatch attaches a batch id to reserved ledger rows.
func SetLedgerBatch(ctx context.Context, q DBTX, ledgerIDs []int64, batchID string) error {
	_, err := q.Exec(ctx, `UPDATE llm_ledger SET batch_id = $2 WHERE id = ANY($1)`, ledgerIDs, batchID)
	return err
}

// StaleReservations lists reservations the sweeper may expire: non-batch
// rows older than ttl, and batch rows whose batch ended (or was never
// recorded) or that are older than batchMaxAge.
func StaleReservations(ctx context.Context, q DBTX, ttl, batchMaxAge time.Duration, limit int) ([]int64, error) {
	rows, err := q.Query(ctx, `
		SELECT l.id FROM llm_ledger l
		LEFT JOIN llm_batches b ON b.id = l.batch_id
		WHERE l.status = 'reserved' AND (
		      (l.batch_id IS NULL AND l.batch_custom_id IS NULL AND l.created_at < now() - $1::interval)
		   OR ((l.batch_id IS NOT NULL OR l.batch_custom_id IS NOT NULL) AND (
		          l.created_at < now() - $2::interval
		       OR (b.id IS NOT NULL AND b.status IN ('applied','failed') AND b.ended_at IS NOT NULL)
		       OR (b.id IS NULL AND l.created_at < now() - $1::interval))))
		ORDER BY l.id LIMIT $3`, ttl.String(), batchMaxAge.String(), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// BudgetDay is declared in api_misc.go.

// GetBudgetDay reads a day row (zero values when absent).
func GetBudgetDay(ctx context.Context, q DBTX, day time.Time) (BudgetDay, error) {
	var b BudgetDay
	err := q.QueryRow(ctx, `SELECT cap_usd::float8, reserved_usd::float8, spent_usd::float8 FROM llm_budget_day WHERE day = $1::date`,
		day.Format("2006-01-02")).Scan(&b.CapUSD, &b.ReservedUSD, &b.SpentUSD)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, nil
	}
	return b, err
}
