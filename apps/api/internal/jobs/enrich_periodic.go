package jobs

import (
	"time"

	"github.com/riverqueue/river"

	"food-pulse/api/internal/llm"
)

// Periodic cadences of the LLM layer (the batch tick uses
// cfg.LLM.BatchPollEvery).
const (
	SweepEvery    = 5 * time.Minute
	BackfillEvery = 15 * time.Minute
)

// enrichPeriodicJobs returns the LLM layer's periodic jobs. They run whether
// or not the crawl schedule is enabled, and only for configured tiers (the
// clients are in d.Extra once addEnrichWorkers ran):
//
//   - llm_reservation_sweep (every 5m) when Claude is configured: only
//     Claude calls (extraction and planner) reserve budget;
//   - enrich_llm_batch (every BatchPollEvery) when Claude is the SDK client;
//   - enrich_llm_backfill (every 15m) when Ollama is configured.
func enrichPeriodicJobs(d *Deps) ([]*river.PeriodicJob, error) {
	var jobs []*river.PeriodicJob
	claude, _ := d.Extra[ExtraClaude].(llm.JSONCompleter)
	if claude != nil {
		jobs = append(jobs, river.NewPeriodicJob(river.PeriodicInterval(SweepEvery),
			func() (river.JobArgs, *river.InsertOpts) { return LLMSweepArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true}))
	}
	if c, _ := claude.(*llm.Claude); c != nil {
		every := d.Cfg.LLM.BatchPollEvery.Duration
		if every <= 0 {
			every = 2 * time.Minute
		}
		jobs = append(jobs, river.NewPeriodicJob(river.PeriodicInterval(every),
			func() (river.JobArgs, *river.InsertOpts) { return EnrichBatchArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true}))
	}
	if o, _ := d.Extra[ExtraOllama].(llm.JSONCompleter); o != nil {
		jobs = append(jobs, river.NewPeriodicJob(river.PeriodicInterval(BackfillEvery),
			func() (river.JobArgs, *river.InsertOpts) { return EnrichBackfillArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true}))
	}
	return jobs, nil
}

// addEnrichPeriodicWorkers registers the workers of the periodic jobs:
// enrich_llm_batch (queue enrich_llm_batch), llm_reservation_sweep and
// enrich_llm_backfill (queue maintenance). They are registered even when a
// tier is off, so a job inserted by hand is never an unknown kind.
func addEnrichPeriodicWorkers(w *river.Workers, _ *Deps, e *enricher) error {
	if err := river.AddWorkerSafely(w, &batchWorker{b: newBatcher(e)}); err != nil {
		return err
	}
	if err := river.AddWorkerSafely(w, &sweepWorker{e: e}); err != nil {
		return err
	}
	return river.AddWorkerSafely(w, &backfillWorker{e: e})
}
