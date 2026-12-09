package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/jobs"
	"bengaluru-food-pulse/api/internal/model"
)

// collect is the CLI form of the Run collection button: it starts a run over
// every enabled target, works the fetch, process and score queues in this
// process, and returns when the run is closed and no work is left. Jobs live
// in Postgres, so an interrupted collect resumes where it stopped when it
// (or the server) starts again.
func collect(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	if err := seed(ctx, pool, log); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	deps := &jobs.Deps{Cfg: cfg, Pool: pool, Log: log, Extra: map[string]any{}}
	if err := wire(ctx, deps); err != nil {
		return err
	}
	river, err := jobs.NewClient(deps)
	if err != nil {
		return fmt.Errorf("river client: %w", err)
	}
	if err := river.Start(ctx); err != nil {
		return fmt.Errorf("river start: %w", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := river.Stop(stopCtx); err != nil {
			log.Warn("river stop", "err", err)
		}
	}()

	run, res, err := jobs.LaunchRun(ctx, river, deps, jobs.LaunchOpts{Trigger: model.TriggerCLI})
	if err != nil {
		return err
	}
	log.Info("collect started", "run_id", run.ID, "enqueued", res.Enqueued, "duplicates", res.Duplicates)

	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Info("collect interrupted; queued jobs resume on the next collect or serve", "run_id", run.ID)
			return nil
		case <-tick.C:
		}
		cur, err := db.GetRun(ctx, pool, run.ID)
		if err != nil {
			return err
		}
		open, err := db.OpenJobCount(ctx, pool, []string{jobs.QueueFetch, jobs.QueueProcess, jobs.QueueScore})
		if err != nil {
			return err
		}
		log.Info("collect progress", "run_id", run.ID, "status", cur.Status, "open_jobs", open)
		if cur.FinishedAt != nil && open == 0 {
			log.Info("collect done", "run_id", run.ID, "status", cur.Status, "stats", string(cur.Stats))
			return nil
		}
	}
}
