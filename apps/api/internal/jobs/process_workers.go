package jobs

import (
	"context"

	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/geo"
	"bengaluru-food-pulse/api/internal/match"
)

// Deps.Extra keys for the processing caches, shared with the LLM layer
// (phase 3 resolves restaurants and LLM region guesses with the same
// gazetteer and index).
const (
	ExtraGeoCache        = "geo.cache"
	ExtraRestaurantIndex = "match.index_cache"
)

// GeoCache returns the shared gazetteer cache, creating it on first use.
// Worker registration is sequential, so no locking is needed.
func GeoCache(d *Deps) *geo.Cache {
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	if c, ok := d.Extra[ExtraGeoCache].(*geo.Cache); ok {
		return c
	}
	c := geo.NewCache(d.Pool, geo.DefaultTTL)
	d.Extra[ExtraGeoCache] = c
	return c
}

// RestaurantIndex returns the shared approved-restaurant index cache,
// creating it on first use.
func RestaurantIndex(d *Deps) *match.IndexCache {
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	if c, ok := d.Extra[ExtraRestaurantIndex].(*match.IndexCache); ok {
		return c
	}
	c := match.NewIndexCache(d.Pool, match.DefaultIndexTTL)
	d.Extra[ExtraRestaurantIndex] = c
	return c
}

// processWorker runs the processing pipeline for one item version
// (kind "process_item", queue "process"; the queue's worker count comes
// from cfg.Queues.Process, 8 by default, in NewClient).
type processWorker struct {
	river.WorkerDefaults[ProcessItemArgs]
	p *processor
}

func (w *processWorker) Work(ctx context.Context, job *river.Job[ProcessItemArgs]) error {
	ins := w.p.inserter
	if ins == nil {
		ins = ClientFrom(ctx)
	}
	_, err := w.p.process(ctx, job.Args, job.ID, ins, false)
	return err
}

// addProcessWorkers registers the process_item worker (processing area).
func addProcessWorkers(w *river.Workers, d *Deps) error {
	return river.AddWorkerSafely(w, &processWorker{p: newProcessor(d)})
}
