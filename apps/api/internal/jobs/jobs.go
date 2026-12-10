// Package jobs wires River: job args, workers, queues, periodic schedule and
// the shared StartRun path used by the scheduler, "Run now" and prompt runs.
//
// Each area registers its workers in its own file so parallel work does not
// collide:
//
//	fetch_workers.go   addFetchWorkers   (collection)
//	process_workers.go addProcessWorkers (processing)
//	enrich_workers.go  addEnrichWorkers  (LLM layer)
//	schedule.go        periodicJobs      (scheduler)
//	maintenance.go     addMaintenanceWorkers
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"food-pulse/api/internal/config"
)

// Client is the River client type used everywhere.
type Client = river.Client[pgx.Tx]

// Deps are shared by all workers. Area-specific dependencies (connectors,
// LLM clients, matchers) are attached in the Extra fields by main.go or built
// lazily by the area's add*Workers function.
type Deps struct {
	Cfg  config.Config
	Pool *pgxpool.Pool
	Log  *slog.Logger

	// Extra carries area-owned dependencies keyed by a package-level key
	// (for example the connector registry). Set before NewClient.
	Extra map[string]any
}

// NewClient builds the River client with every queue and worker registered.
// It does not start it.
func NewClient(d *Deps) (*Client, error) {
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	workers := river.NewWorkers()
	for name, add := range map[string]func(*river.Workers, *Deps) error{
		"fetch":       addFetchWorkers,
		"process":     addProcessWorkers,
		"enrich":      addEnrichWorkers,
		"maintenance": addMaintenanceWorkers,
	} {
		if err := add(workers, d); err != nil {
			return nil, fmt.Errorf("register %s workers: %w", name, err)
		}
	}
	periodic, err := periodicJobs(d)
	if err != nil {
		return nil, fmt.Errorf("periodic jobs: %w", err)
	}
	q := d.Cfg.Queues
	cfg := &river.Config{
		Logger: d.Log.With("component", "river"),
		Queues: map[string]river.QueueConfig{
			QueueFetchYouTube:   {MaxWorkers: max(1, q.FetchYouTube)},
			QueueFetchInstagram: {MaxWorkers: max(1, q.FetchInstagram)},
			QueueFetchReddit:    {MaxWorkers: max(1, q.FetchReddit)},
			QueueProcess:        {MaxWorkers: max(1, q.Process)},
			QueueEnrichLLM:      {MaxWorkers: max(1, q.EnrichLLM)},
			QueueEnrichLLMBatch: {MaxWorkers: max(1, q.EnrichLLMBatch)},
			QueueMaintenance:    {MaxWorkers: max(1, q.Maintenance)},
		},
		Workers:      workers,
		PeriodicJobs: periodic,
	}
	return river.NewClient(riverpgxv5.New(d.Pool), cfg)
}

// InsertOnlyClient builds a client that can insert jobs but works none
// (used by tests and CLI commands).
func InsertOnlyClient(pool *pgxpool.Pool) (*Client, error) {
	return river.NewClient(riverpgxv5.New(pool), &river.Config{})
}

// ErrBlocked marks a temporary block (quota, breaker, budget); workers turn it
// into river.JobSnooze rather than failing the job.
var ErrBlocked = errors.New("blocked")

// Ctx helpers ------------------------------------------------------------

// ClientFrom returns the River client inside a worker.
func ClientFrom(ctx context.Context) *Client { return river.ClientFromContext[pgx.Tx](ctx) }
