// Command server is the single Bengaluru Food Pulse binary: HTTP API, River workers
// and the scheduler in one process.
//
//	server          serve (migrate + seed + API + workers + scheduler)
//	server migrate  apply migrations and exit
//	server seed     apply migrations, load seeds and exit
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/api"
	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/jobs"
	"bengaluru-food-pulse/api/internal/match"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if err := run(cmd, log); err != nil {
		log.Error("fatal", "cmd", cmd, "err", err)
		os.Exit(1)
	}
}

func run(cmd string, log *slog.Logger) error {
	cfg, err := config.Load("")
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.Env.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool, log); err != nil {
		return err
	}

	switch cmd {
	case "migrate":
		return nil
	case "seed":
		return seed(ctx, pool, log)
	case "serve":
		return serve(ctx, cfg, pool, log)
	case "collect":
		return collect(ctx, cfg, pool, log)
	case "probe-aliases":
		return probeAliases(ctx, cfg, pool, log)
	case "mentions":
		return mentionsCmd(ctx, cfg, pool, log)
	default:
		return fmt.Errorf("unknown command %q (want serve, collect, mentions, migrate, seed or probe-aliases)", cmd)
	}
}

func serve(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	if cfg.Env.SeedOnStart {
		if err := seed(ctx, pool, log); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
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
	log.Info("river started", "queues", cfg.Queues)

	srv := &api.Server{Cfg: cfg, Pool: pool, Log: log, River: river, Jobs: deps, Extra: deps.Extra}
	httpServer := &http.Server{
		Addr:              cfg.Env.HTTPAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http listening", "addr", cfg.Env.HTTPAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
	}

	// Graceful shutdown: stop accepting HTTP, then let River finish running
	// jobs (cancel them if they overrun), then close the pool via defer.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Error("http shutdown", "err", err)
	}
	riverCtx, cancelRiver := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelRiver()
	if err := river.Stop(riverCtx); err != nil {
		log.Warn("river did not stop in time; cancelling running jobs", "err", err)
		hardCtx, cancelHard := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelHard()
		if err := river.StopAndCancel(hardCtx); err != nil {
			log.Error("river stop and cancel", "err", err)
		}
	}
	log.Info("shutdown complete")
	return nil
}

// seed loads the region tree, targets, model prices and the restaurant
// catalogue. Every step is idempotent.
func seed(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	rep, err := db.Seed(ctx, pool)
	if err != nil {
		return err
	}
	cat, err := match.SeedRestaurants(ctx, pool)
	if err != nil {
		return err
	}
	log.Info("seed complete", "report", rep.String(), "restaurants", cat.Restaurants, "aliases", cat.Aliases,
		"instagram_accounts", cat.Accounts)
	return nil
}
