package llm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
)

// Ledger reserves, settles and releases Claude spend against the daily cap
// (llm_budget_day, cap = LLM_DAILY_CAP_USD) and the run cap
// (crawl_runs.llm_cap_usd). Every Claude call reserves before it is sent.
type Ledger struct {
	Pool *pgxpool.Pool
	Cfg  config.Config
	Now  func() time.Time // tests
}

// NewLedger builds a ledger.
func NewLedger(cfg config.Config, pool *pgxpool.Pool) *Ledger {
	return &Ledger{Pool: pool, Cfg: cfg, Now: time.Now}
}

// Reservation identifies one reserve call.
type Reservation struct {
	Model         string
	Purpose       string
	RunID         *int64
	JobID         *int64
	EstimateUSD   float64
	BatchID       *string
	BatchCustomID *string
}

func (l *Ledger) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Price loads the model's prices.
func (l *Ledger) Price(ctx context.Context, model string) (db.ModelPrice, error) {
	p, err := db.GetModelPrice(ctx, l.Pool, model)
	if errors.Is(err, db.ErrNotFound) {
		return p, fmt.Errorf("%w: no model_prices row for %s", ErrNotConfigured, model)
	}
	return p, err
}

// Reserve reserves r.EstimateUSD in one transaction (day row, run row,
// ledger row). ErrBudgetExhausted when a cap would be exceeded.
func (l *Ledger) Reserve(ctx context.Context, r Reservation) (int64, error) {
	var id int64
	err := db.InTx(ctx, l.Pool, func(tx pgx.Tx) error {
		var err error
		id, err = l.ReserveTx(ctx, tx, r)
		return err
	})
	return id, err
}

// ReserveTx is Reserve inside the caller's transaction (batch submission
// reserves every request of a batch in one transaction).
func (l *Ledger) ReserveTx(ctx context.Context, tx pgx.Tx, r Reservation) (int64, error) {
	purpose := r.Purpose
	if purpose == "" {
		purpose = PurposeExtract
	}
	id, err := db.ReserveLLM(ctx, tx, db.LLMReservation{
		Day: l.Cfg.Day(l.now()), DayCapUSD: l.Cfg.Env.LLMDailyCapUSD, EstimateUSD: r.EstimateUSD,
		RunID: r.RunID, JobID: r.JobID, Model: r.Model, Purpose: purpose, BatchID: r.BatchID, BatchCustomID: r.BatchCustomID,
	})
	if errors.Is(err, db.ErrBudget) {
		return 0, ErrBudgetExhausted
	}
	return id, err
}

// Settle records the actual cost from usage and returns it.
func (l *Ledger) Settle(ctx context.Context, ledgerID int64, p db.ModelPrice, u Usage, batched bool, requestID string) (float64, error) {
	cost := CostUSD(p, u, batched)
	err := db.InTx(ctx, l.Pool, func(tx pgx.Tx) error {
		return l.SettleTx(ctx, tx, ledgerID, cost, u, requestID)
	})
	return cost, err
}

// SettleTx is Settle inside the caller's transaction with a computed cost.
func (l *Ledger) SettleTx(ctx context.Context, tx pgx.Tx, ledgerID int64, cost float64, u Usage, requestID string) error {
	return db.SettleLLM(ctx, tx, db.LLMSettlement{
		LedgerID: ledgerID, ActualUSD: cost, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheWriteTokens: u.CacheWriteTokens, CacheReadTokens: u.CacheReadTokens, RequestID: requestID,
	})
}

// Release gives the reservation back (call failed, nothing billed). It uses
// a fresh context so a cancelled request context still releases.
func (l *Ledger) Release(ctx context.Context, ledgerID int64, reason string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return db.InTx(ctx, l.Pool, func(tx pgx.Tx) error { return db.ReleaseLLM(ctx, tx, ledgerID, reason) })
}
