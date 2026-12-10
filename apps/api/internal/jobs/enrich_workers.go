package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/llm"
)

// Deps.Extra keys for the LLM clients. A value of type llm.JSONCompleter
// replaces the client built from Deps.Cfg; a key present with a nil value
// disables that tier (tests).
const (
	ExtraOllama = "llm.ollama"
	ExtraClaude = "llm.claude"
)

// Tier names (EnrichLLMArgs.Tier).
const (
	TierOllama = llm.ProviderOllama
	TierClaude = llm.ProviderClaude
)

// Enrich outcomes.
const (
	EnrichApplied   = "applied"
	EnrichSkipped   = "skipped"    // missing, deleted, other version, already extracted, tier off
	EnrichBatched   = "batched"    // queued for the Claude Batch API
	EnrichInvalid   = "invalid"    // reply failed validation (stored with no mentions)
	EnrichEscalated = "escalated"  // Ollama result stored and a Claude job inserted
	EnrichStale     = "superseded" // item changed during the call
)

// enricher runs the LLM tier for one item version.
type enricher struct {
	cfg    config.Config
	pool   *pgxpool.Pool
	log    *slog.Logger
	gaz    *geo.Cache
	ollama llm.JSONCompleter
	claude llm.JSONCompleter
	// inserter replaces ClientFrom(ctx) when set (tests).
	inserter JobInserter
	now      func() time.Time
}

// completerFromExtra returns (completer, true) when key is set in Extra.
func completerFromExtra(d *Deps, key string) (llm.JSONCompleter, bool) {
	v, ok := d.Extra[key]
	if !ok {
		return nil, false
	}
	c, _ := v.(llm.JSONCompleter)
	return c, true
}

// llmClients returns the Ollama and Claude completers: from Deps.Extra when
// set, else built from d.Cfg (and stored back so every worker shares them).
// Neither constructor contacts its server, so a down Ollama never fails
// NewClient. Claude without ANTHROPIC_API_KEY is nil: the tier stops at
// Ollama.
func llmClients(d *Deps) (ollama, claude llm.JSONCompleter) {
	log := d.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	var ok bool
	if ollama, ok = completerFromExtra(d, ExtraOllama); !ok {
		if o, err := llm.NewOllama(d.Cfg, log); err != nil {
			log.Warn("ollama tier disabled", "err", err)
			d.Extra[ExtraOllama] = nil
		} else {
			ollama = o
			d.Extra[ExtraOllama] = o
		}
	}
	if claude, ok = completerFromExtra(d, ExtraClaude); !ok {
		if c, err := llm.NewClaude(d.Cfg, d.Pool, log); err != nil {
			if errors.Is(err, llm.ErrNotConfigured) {
				log.Info("claude tier off", "reason", err.Error())
			} else {
				log.Error("claude tier disabled", "err", err)
			}
			d.Extra[ExtraClaude] = nil
		} else {
			claude = c
			d.Extra[ExtraClaude] = c
		}
	}
	return ollama, claude
}

func newEnricher(d *Deps) *enricher {
	log := d.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	o, c := llmClients(d)
	return &enricher{cfg: d.Cfg, pool: d.Pool, log: log.With("component", "enrich"), gaz: GeoCache(d),
		ollama: o, claude: c, now: time.Now}
}

// enrichResult describes one run of the enrich job.
type enrichResult struct {
	Outcome   string
	Escalated string // escalation reason ("" = none)
	Applied   applyResult
	CostUSD   float64
	LedgerID  *int64
}

// untilNextDay is the wait until one minute past the next Asia/Kolkata
// midnight, when the daily budget row changes.
func untilNextDay(cfg config.Config, now time.Time) time.Duration {
	t := now.In(cfg.Location())
	next := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 1, 0, 0, t.Location())
	return next.Sub(now)
}

// extractRequest builds the extraction request for an item.
func (e *enricher) extractRequest(it db.EnrichItem, runID, jobID int64) (llm.JSONRequest, bool) {
	req, inj := llm.ExtractRequest(llm.ItemMeta{
		Platform: it.Platform, Kind: it.Kind, URL: it.URL, TargetRegion: it.TargetRegion, PublishedAt: it.PublishedAt,
	}, it.Title, it.BodyText, e.cfg.LLM.MaxInputChars, e.cfg.LLM.ExtractMaxTokens)
	if runID != 0 {
		r := runID
		req.RunID = &r
	}
	if jobID != 0 {
		j := jobID
		req.JobID = &j
	}
	return req, inj
}

// loadForTier loads the item and reports whether the tier should run
// (item present, not deleted, at args.Version, no extraction yet).
func (e *enricher) loadForTier(ctx context.Context, itemID int64, version int, method string) (db.EnrichItem, bool, error) {
	it, err := db.GetEnrichItem(ctx, e.pool, itemID)
	if errors.Is(err, db.ErrNotFound) {
		return it, false, nil
	}
	if err != nil {
		return it, false, err
	}
	if it.Deleted || it.Version != version {
		return it, false, nil
	}
	done, err := db.LLMExtractionExists(ctx, e.pool, it.ID, it.Version, method, llm.ExtractPrompt.SHA256)
	if err != nil {
		return it, false, err
	}
	return it, !done, nil
}

// work runs one enrich job. Budget exhaustion and spend limits come back as
// llm.ErrBudgetExhausted / llm.ErrSpendLimit for the worker to map.
func (e *enricher) work(ctx context.Context, args EnrichLLMArgs, jobID int64, ins JobInserter) (enrichResult, error) {
	var res enrichResult
	log := e.log.With("run_id", args.RunID, "job_id", jobID, "item_id", args.ItemID, "tier", args.Tier)
	var comp llm.JSONCompleter
	switch args.Tier {
	case TierOllama:
		comp = e.ollama
	case TierClaude:
		comp = e.claude
	default:
		return res, fmt.Errorf("enrich: unknown tier %q", args.Tier)
	}
	if comp == nil {
		log.Info("enrich tier not configured; skipping")
		res.Outcome = EnrichSkipped
		return res, nil
	}
	log = log.With("provider", comp.Provider(), "model", comp.Model())
	it, run, err := e.loadForTier(ctx, args.ItemID, args.Version, comp.Provider())
	if err != nil {
		return res, err
	}
	if !run {
		log.Info("enrich skipped: item missing, deleted, at another version or already extracted")
		res.Outcome = EnrichSkipped
		return res, nil
	}

	// Claude: prompt runs call synchronously (the user is waiting); all
	// other Claude work goes through the Batch API at half price.
	if args.Tier == TierClaude {
		trig := ""
		if args.RunID != 0 {
			if trig, err = db.RunTrigger(ctx, e.pool, args.RunID); err != nil {
				return res, err
			}
		}
		if trig != "prompt" {
			return e.queueBatch(ctx, args, jobID, log)
		}
	}

	req, inj := e.extractRequest(it, args.RunID, jobID)
	resp, err := comp.CompleteJSON(ctx, req)
	res.CostUSD, res.LedgerID = resp.CostUSD, resp.LedgerID
	if resp.LedgerID != nil {
		log = log.With("ledger_id", *resp.LedgerID, "cost_usd", resp.CostUSD)
	}
	in := applyInput{Item: it, Version: args.Version, Method: comp.Provider(), Model: comp.Model(),
		PromptID: llm.ExtractPrompt.ID, PromptSHA: llm.ExtractPrompt.SHA256, LedgerID: resp.LedgerID, Stop: resp.StopReason}
	switch {
	case errors.Is(err, llm.ErrInvalidOutput):
		// Stored with no mentions so a billed Claude reply is not paid for
		// again on retry; an Ollama failure escalates to Claude.
		log.Warn("llm output invalid", "err", err)
		res.Outcome = EnrichInvalid
		in.Invalid = err.Error()
		in.Ex = llm.Extraction{Restaurants: []llm.ExtractedRestaurant{}, InjectionSuspected: inj}
	case err != nil:
		return res, err
	default:
		ex, perr := llm.ParseExtraction(resp.Output)
		if perr != nil {
			return res, perr
		}
		ex.InjectionSuspected = inj
		ex.FilterEvidence(llm.ItemText(it.Title, it.BodyText))
		in.Ex = ex
	}
	return e.store(ctx, args, ins, in, res, log)
}

// store applies the result and, for the Ollama tier, inserts the Claude
// escalation in the same transaction.
func (e *enricher) store(ctx context.Context, args EnrichLLMArgs, ins JobInserter, in applyInput,
	res enrichResult, log *slog.Logger) (enrichResult, error) {
	gaz, err := e.gaz.Get(ctx)
	if err != nil {
		return res, fmt.Errorf("gazetteer: %w", err)
	}
	if args.Tier == TierOllama && e.claude != nil {
		if in.Invalid != "" {
			res.Escalated = "ollama_invalid_output"
		} else {
			res.Escalated = escalationReason(e.cfg.LLM, in.Item, in.Ex.Confidence)
		}
	}
	err = db.InTx(ctx, e.pool, func(tx pgx.Tx) error {
		ar, err := applyExtraction(ctx, tx, e.cfg.Confidence, gaz, in)
		if err != nil {
			return err
		}
		res.Applied = ar
		if res.Escalated == "" || !ar.Applied {
			return nil
		}
		if ins == nil {
			log.Warn("no job client; claude escalation not inserted", "reason", res.Escalated)
			res.Escalated = ""
			return nil
		}
		if _, err := ins.InsertTx(ctx, tx, EnrichLLMArgs{ItemID: args.ItemID, Version: args.Version,
			Tier: TierClaude, Reason: res.Escalated, RunID: args.RunID}, nil); err != nil {
			return fmt.Errorf("insert claude escalation: %w", err)
		}
		return nil
	})
	if errors.Is(err, errEnrichStale) {
		res.Outcome = EnrichStale
		log.Info("enrich superseded by a newer version; rolled back")
		return res, nil
	}
	if err != nil {
		return res, err
	}
	switch {
	case !res.Applied.Applied:
		res.Outcome, res.Escalated = EnrichSkipped, ""
	case res.Outcome == EnrichInvalid:
	case res.Escalated != "":
		res.Outcome = EnrichEscalated
	default:
		res.Outcome = EnrichApplied
	}
	log.Info("enrich done", "outcome", res.Outcome, "confidence", in.Ex.Confidence, "restaurants", len(in.Ex.Restaurants),
		"dropped_no_evidence", in.Ex.Dropped, "mentions", len(res.Applied.Mentions),
		"injection_suspected", in.Ex.InjectionSuspected, "escalated", res.Escalated)
	return res, nil
}

// queueBatch hands a non-prompt Claude job to the Batch API queue
// (llm_batch_pending; the enrich_llm_batch worker submits it).
func (e *enricher) queueBatch(ctx context.Context, args EnrichLLMArgs, jobID int64, log *slog.Logger) (enrichResult, error) {
	var runID *int64
	if args.RunID != 0 {
		r := args.RunID
		runID = &r
	}
	j := jobID
	added, err := db.EnqueueBatchPending(ctx, e.pool, args.ItemID, args.Version, runID, &j)
	if err != nil {
		return enrichResult{}, err
	}
	log.Info("claude extraction queued for the batch API", "added", added)
	return enrichResult{Outcome: EnrichBatched}, nil
}

// enrichWorker is kind "enrich_llm" on queue enrich_llm (1 worker by
// default, cfg.Queues.EnrichLLM).
type enrichWorker struct {
	river.WorkerDefaults[EnrichLLMArgs]
	e *enricher
}

func (w *enrichWorker) Work(ctx context.Context, job *river.Job[EnrichLLMArgs]) error {
	ins := w.e.inserter
	if ins == nil {
		ins = ClientFrom(ctx)
	}
	_, err := w.e.work(ctx, job.Args, job.ID, ins)
	return mapLLMError(w.e.cfg, w.e.now(), w.e.log.With("job_id", job.ID, "item_id", job.Args.ItemID), err)
}

// mapLLMError turns budget exhaustion into a snooze until the next IST day
// (the Ollama result is already stored) and a provider spend limit into a
// cancel (never retried). Other errors go to River's retry with backoff.
func mapLLMError(cfg config.Config, now time.Time, log *slog.Logger, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, llm.ErrBudgetExhausted):
		d := untilNextDay(cfg, now)
		log.Warn("llm budget exhausted; snoozing until the next IST day", "snooze", d.String())
		return river.JobSnooze(d)
	case errors.Is(err, llm.ErrSpendLimit):
		log.Error("provider spend limit reached; cancelling job", "err", err)
		return river.JobCancel(err)
	}
	return err
}

// addEnrichWorkers registers enrich_llm plus the batch, sweeper and
// backfill workers (enrich_periodic.go).
func addEnrichWorkers(w *river.Workers, d *Deps) error {
	e := newEnricher(d)
	if err := river.AddWorkerSafely(w, &enrichWorker{e: e}); err != nil {
		return err
	}
	return addEnrichPeriodicWorkers(w, d, e)
}
