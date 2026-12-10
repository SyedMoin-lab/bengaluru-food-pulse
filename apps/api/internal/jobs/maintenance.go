package jobs

import (
	"context"

	"github.com/riverqueue/river"
)

// PingArgs is a no-op job used to check that the worker pool is alive.
type PingArgs struct{}

func (PingArgs) Kind() string { return "ping" }

func (PingArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: QueueMaintenance} }

type pingWorker struct{ river.WorkerDefaults[PingArgs] }

func (pingWorker) Work(context.Context, *river.Job[PingArgs]) error { return nil }

func addMaintenanceWorkers(w *river.Workers, _ *Deps) error {
	return river.AddWorkerSafely(w, &pingWorker{})
}
