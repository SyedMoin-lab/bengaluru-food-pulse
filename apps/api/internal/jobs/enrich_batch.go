package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/llm"
)

// BatchLockKey is the session advisory lock that keeps one batch
// submitter/poller running at a time.
const BatchLockKey int64 = 0x70756c7365627463 // "pulsebtc"

// Batch tuning.
const (
	batchSubmitLimit   = 500            // pending rows considered per tick
	batchMaxWait       = time.Hour      // submit fewer than BatchMinItems once the oldest waited this long
	batchReserveMaxAge = 25 * time.Hour // sweeper: batch reservations older than this are stale
	batchMaxAttempts   = 3              // errored/expired requests are requeued up to this many times
	sweepLimit         = 500
	backfillLimit      = 200
)

// EnrichBatchArgs is the periodic batch tick (submit + poll), queue
// enrich_llm_batch.
type EnrichBatchArgs struct{}

func (EnrichBatchArgs) Kind() string { return "enrich_llm_batch" }

func (EnrichBatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueEnrichLLMBatch, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// LLMSweepArgs expires stale reservations (queue maintenance).
type LLMSweepArgs struct{}

func (LLMSweepArgs) Kind() string { return "llm_reservation_sweep" }

func (LLMSweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueMaintenance, MaxAttempts: 3}
}

// EnrichBackfillArgs enqueues Ollama jobs for items the LLM tier missed
// (queue maintenance).
type EnrichBackfillArgs struct{}

func (EnrichBackfillArgs) Kind() string { return "enrich_llm_backfill" }

func (EnrichBackfillArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueMaintenance, MaxAttempts: 3}
}

// batcher submits pending Claude work as Message Batches and applies the
// results.
type batcher struct {
	e   *enricher
	c   *llm.Claude
	log *slog.Logger
	now func() time.Time
}

func newBatcher(e *enricher) *batcher {
	c, _ := e.claude.(*llm.Claude)
	return &batcher{e: e, c: c, log: e.log.With("component", "enrich_batch"), now: time.Now}
}

// BatchTickResult reports one tick.
type batchTickResult struct {
	Locked    bool
	Submitted string // batch id
	Requests  int
	Applied   int // results applied
	Released  int
	Requeued  int
}

// tick polls open batches, then submits pending work. Only one tick runs
// at a time (session advisory lock on a dedicated connection).
func (b *batcher) tick(ctx context.Context) (batchTickResult, error) {
	var res batchTickResult
	if b.c == nil {
		return res, nil
	}
	conn, err := b.e.pool.Acquire(ctx)
	if err != nil {
		return res, err
	}
	defer conn.Release()
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, BatchLockKey).Scan(&res.Locked); err != nil {
		return res, err
	}
	if !res.Locked {
		b.log.Info("another batch tick holds the lock; skipping")
		return res, nil
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(uctx, `SELECT pg_advisory_unlock($1)`, BatchLockKey)
	}()
	if err := b.poll(ctx, &res); err != nil {
		return res, err
	}
	err = b.submit(ctx, &res)
	return res, err
}

// poll refreshes open batches and applies the results of ended ones.
func (b *batcher) poll(ctx context.Context, res *batchTickResult) error {
	ids, err := db.OpenBatches(ctx, b.e.pool)
	if err != nil {
		return err
	}
	for _, id := range ids {
		info, err := b.c.GetBatch(ctx, id)
		if err != nil {
			return err
		}
		status := info.Status
		if err := db.UpdateBatch(ctx, b.e.pool, id, status, info.Succeeded, info.Errored, info.Canceled, info.Expired, info.EndedAt); err != nil {
			return err
		}
		if status != "ended" {
			continue
		}
		if err := b.applyBatch(ctx, id, res); err != nil {
			return fmt.Errorf("apply batch %s: %w", id, err)
		}
	}
	return nil
}

// releasePending gives a request's reservation back and requeues or drops it.
func (b *batcher) releasePending(ctx context.Context, p db.BatchPending, reason string, requeue bool, res *batchTickResult) error {
	return db.InTx(ctx, b.e.pool, func(tx pgx.Tx) error {
		if p.LedgerID != nil {
			if err := db.ReleaseLLM(ctx, tx, *p.LedgerID, reason); err != nil {
				return err
			}
			res.Released++
		}
		if requeue && p.Attempts+1 < batchMaxAttempts {
			res.Requeued++
			return db.RequeuePending(ctx, tx, p.ItemID, p.Version)
		}
		return db.DeletePending(ctx, tx, p.ItemID, p.Version)
	})
}

// applyBatch streams the results (any order, keyed by custom_id): succeeded
// ones are settled at the batch rate and applied, errored/canceled ones
// released (errored requeued), expired ones released and requeued.
func (b *batcher) applyBatch(ctx context.Context, batchID string, res *batchTickResult) error {
	price, err := b.c.Ledger().Price(ctx, b.c.Model())
	if err != nil {
		return err
	}
	gaz, err := b.e.gaz.Get(ctx)
	if err != nil {
		return err
	}
	err = b.c.BatchResults(ctx, batchID, func(r llm.BatchResult) error {
		p, err := db.PendingByCustomID(ctx, b.e.pool, batchID, r.CustomID)
		if errors.Is(err, db.ErrNotFound) {
			return nil // already applied on an earlier tick
		}
		if err != nil {
			return err
		}
		log := b.log.With("batch_id", batchID, "custom_id", r.CustomID, "item_id", p.ItemID, "ledger_id", p.LedgerID,
			"run_id", p.RunID, "result", r.Type)
		switch r.Type {
		case "succeeded":
			if err := b.applySucceeded(ctx, gaz, price, p, r, log); err != nil {
				return err
			}
			res.Applied++
			return nil
		case "expired":
			log.Info("batch request expired; requeued")
			return b.releasePending(ctx, p, "batch request expired", true, res)
		case "errored":
			log.Warn("batch request errored", "error", r.Error)
			return b.releasePending(ctx, p, "batch request errored: "+r.Error, true, res)
		default: // canceled
			return b.releasePending(ctx, p, "batch request "+r.Type, false, res)
		}
	})
	if err != nil {
		return err
	}
	left, err := db.LeftoverPending(ctx, b.e.pool, batchID)
	if err != nil {
		return err
	}
	for _, p := range left {
		if err := b.releasePending(ctx, p, "no result for request", true, res); err != nil {
			return err
		}
	}
	return db.MarkBatchApplied(ctx, b.e.pool, batchID)
}

func (b *batcher) applySucceeded(ctx context.Context, gaz *geo.Gazetteer, price db.ModelPrice, p db.BatchPending,
	r llm.BatchResult, log *slog.Logger) error {
	usage := llm.UsageOf(r.Message.Usage)
	cost := llm.CostUSD(price, usage, true)
	settle := func(tx pgx.Tx) error {
		if p.LedgerID == nil {
			return nil
		}
		return b.c.Ledger().SettleTx(ctx, tx, *p.LedgerID, cost, usage, r.Message.ID)
	}
	it, err := db.GetEnrichItem(ctx, b.e.pool, p.ItemID)
	stale := errors.Is(err, db.ErrNotFound) || (err == nil && (it.Deleted || it.Version != p.Version))
	if err != nil && !stale {
		return err
	}
	if !stale {
		in := applyInput{Item: it, Version: p.Version, Method: llm.ProviderClaude, Model: b.c.Model(),
			PromptID: llm.ExtractPrompt.ID, PromptSHA: llm.ExtractPrompt.SHA256, LedgerID: p.LedgerID,
			Stop: string(r.Message.StopReason)}
		inj := llm.InjectionSuspected(llm.ItemText(it.Title, it.BodyText))
		out, verr := llm.MessageOutput(r.Message, llm.ExtractSchema)
		if verr == nil {
			ex, perr := llm.ParseExtraction(out)
			verr = perr
			ex.InjectionSuspected = inj
			ex.FilterEvidence(llm.ItemText(it.Title, it.BodyText))
			in.Ex = ex
		}
		if verr != nil {
			in.Invalid = verr.Error()
			in.Ex = llm.Extraction{Restaurants: []llm.ExtractedRestaurant{}, InjectionSuspected: inj}
		}
		err = db.InTx(ctx, b.e.pool, func(tx pgx.Tx) error {
			if err := settle(tx); err != nil {
				return err
			}
			if _, err := applyExtraction(ctx, tx, b.e.cfg.Confidence, gaz, in); err != nil {
				return err
			}
			return db.DeletePending(ctx, tx, p.ItemID, p.Version)
		})
		if err == nil {
			log.Info("batch result applied", "cost_usd", cost, "restaurants", len(in.Ex.Restaurants), "invalid", in.Invalid != "")
			return nil
		}
		if !errors.Is(err, errEnrichStale) {
			return err
		}
	}
	// The item changed or vanished: settle the spend, drop the request.
	log.Info("batch result for a superseded item; settled, not applied", "cost_usd", cost)
	return db.InTx(ctx, b.e.pool, func(tx pgx.Tx) error {
		if err := settle(tx); err != nil {
			return err
		}
		return db.DeletePending(ctx, tx, p.ItemID, p.Version)
	})
}

// submit sends pending work when at least BatchMinItems wait or the oldest
// waited an hour. Each request is reserved at the batch-discounted estimate
// (ledger rows carry batch_custom_id, then batch_id); a budget shortfall
// stops adding requests (the rest stay pending).
func (b *batcher) submit(ctx context.Context, res *batchTickResult) error {
	rows, err := db.UnsentBatchPending(ctx, b.e.pool, batchSubmitLimit)
	if err != nil || len(rows) == 0 {
		return err
	}
	if len(rows) < max(1, b.e.cfg.LLM.BatchMinItems) && b.now().Sub(rows[0].EnqueuedAt) < batchMaxWait {
		return nil
	}
	var reqs []llm.BatchRequest
	var items []db.BatchPending
	releaseAll := func(reason string) {
		for _, p := range items {
			if p.LedgerID != nil {
				if err := b.c.Ledger().Release(ctx, *p.LedgerID, reason); err != nil {
					b.log.Error("release batch reservation", "ledger_id", *p.LedgerID, "err", err)
				}
			}
		}
	}
	for _, p := range rows {
		it, run, err := b.e.loadForTier(ctx, p.ItemID, p.Version, llm.ProviderClaude)
		if err != nil {
			releaseAll("submit failed")
			return err
		}
		if !run {
			if err := db.DeletePending(ctx, b.e.pool, p.ItemID, p.Version); err != nil {
				releaseAll("submit failed")
				return err
			}
			continue
		}
		var runID, jobID int64
		if p.RunID != nil {
			runID = *p.RunID
		}
		if p.JobID != nil {
			jobID = *p.JobID
		}
		req, _ := b.e.extractRequest(it, runID, jobID)
		est, err := b.c.EstimateUSD(ctx, req, true)
		if err != nil {
			releaseAll("submit failed")
			return err
		}
		customID := fmt.Sprintf("i%d-v%d", p.ItemID, p.Version)
		lid, err := b.c.Ledger().Reserve(ctx, llm.Reservation{Model: b.c.Model(), Purpose: llm.PurposeExtract,
			RunID: req.RunID, JobID: req.JobID, EstimateUSD: est, BatchCustomID: &customID})
		if errors.Is(err, llm.ErrBudgetExhausted) {
			b.log.Warn("llm budget exhausted; remaining batch items wait", "queued", len(items), "waiting", len(rows)-len(items))
			break
		}
		if err != nil {
			releaseAll("submit failed")
			return err
		}
		p.CustomID, p.LedgerID = &customID, &lid
		items = append(items, p)
		reqs = append(reqs, llm.BatchRequest{CustomID: customID, Req: req})
	}
	if len(reqs) == 0 {
		return nil
	}
	batchID, err := b.c.CreateBatch(ctx, reqs)
	if err != nil {
		releaseAll(err.Error())
		return err
	}
	if err := db.InTx(ctx, b.e.pool, func(tx pgx.Tx) error {
		return db.RecordBatch(ctx, tx, db.BatchSubmitted{BatchID: batchID, Items: items})
	}); err != nil {
		// The batch exists but is not recorded: its reservations stay
		// 'reserved' with batch_custom_id set and the sweeper expires them.
		return fmt.Errorf("record batch %s: %w", batchID, err)
	}
	res.Submitted, res.Requests = batchID, len(reqs)
	b.log.Info("batch submitted", "batch_id", batchID, "requests", len(reqs))
	return nil
}

// sweep expires stale reservations: non-batch rows older than
// ReservationTTL; batch rows only once their batch is applied/failed, when
// no batch was recorded within ReservationTTL, or after 25h.
func sweepReservations(ctx context.Context, e *enricher) (int, error) {
	ttl := e.cfg.LLM.ReservationTTL.Duration
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	ids, err := db.StaleReservations(ctx, e.pool, ttl, batchReserveMaxAge, sweepLimit)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := db.InTx(ctx, e.pool, func(tx pgx.Tx) error {
			return db.ExpireLLM(ctx, tx, id, "reservation expired by sweeper")
		}); err != nil {
			return 0, err
		}
	}
	if len(ids) > 0 {
		e.log.Warn("expired stale llm reservations", "count", len(ids))
	}
	return len(ids), nil
}

// backfill enqueues Ollama jobs for items with enrich_reason and no LLM
// extraction at their current version (bounded per tick; River uniqueness
// skips items whose job already exists).
func backfill(ctx context.Context, e *enricher, ins JobInserter) (int, error) {
	if e.ollama == nil || ins == nil {
		return 0, nil
	}
	cands, err := db.BackfillCandidates(ctx, e.pool, backfillLimit)
	if err != nil || len(cands) == 0 {
		return 0, err
	}
	n := 0
	err = db.InTx(ctx, e.pool, func(tx pgx.Tx) error {
		for _, c := range cands {
			r, err := ins.InsertTx(ctx, tx, EnrichLLMArgs{ItemID: c[0], Version: int(c[1]), Tier: TierOllama, Reason: "backfill"}, nil)
			if err != nil {
				return err
			}
			if r != nil && !r.UniqueSkippedAsDuplicate {
				n++
			}
		}
		return nil
	})
	if n > 0 {
		e.log.Info("enrich backfill enqueued", "jobs", n)
	}
	return n, err
}

type batchWorker struct {
	river.WorkerDefaults[EnrichBatchArgs]
	b *batcher
}

func (w *batchWorker) Work(ctx context.Context, job *river.Job[EnrichBatchArgs]) error {
	_, err := w.b.tick(ctx)
	return mapLLMError(w.b.e.cfg, w.b.now(), w.b.log.With("job_id", job.ID), err)
}

type sweepWorker struct {
	river.WorkerDefaults[LLMSweepArgs]
	e *enricher
}

func (w *sweepWorker) Work(ctx context.Context, _ *river.Job[LLMSweepArgs]) error {
	_, err := sweepReservations(ctx, w.e)
	return err
}

type backfillWorker struct {
	river.WorkerDefaults[EnrichBackfillArgs]
	e *enricher
}

func (w *backfillWorker) Work(ctx context.Context, _ *river.Job[EnrichBackfillArgs]) error {
	ins := w.e.inserter
	if ins == nil {
		ins = ClientFrom(ctx)
	}
	_, err := backfill(ctx, w.e, ins)
	return err
}
