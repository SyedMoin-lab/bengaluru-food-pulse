package jobs

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
	"bengaluru-food-pulse/api/internal/testdb"
)

const testSalt = "test-author-salt"

// fakeConn is a scripted connector.
type fakeConn struct {
	mu       sync.Mutex
	platform model.Platform
	fetch    func(ctx context.Context, t model.Target, c model.Cursor, b connectors.Budget) (model.FetchResult, error)
	calls    int
	budgets  []connectors.Budget

	// Reddit archive extras.
	tree    func(postID, sub string) (model.FetchResult, error)
	byIDs   func(names []string) (model.FetchResult, error)
	idCalls [][]string
	trees   []string

	// YouTube refresh extras.
	base       string
	refreshV   func(ids []string) (model.FetchResult, []string, error)
	refreshC   func(ids []string) (model.FetchResult, []string, error)
	refreshIDs [][]string
}

func (f *fakeConn) Platform() model.Platform { return f.platform }

func (f *fakeConn) Fetch(ctx context.Context, t model.Target, c model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	f.mu.Lock()
	f.calls++
	f.budgets = append(f.budgets, b)
	f.mu.Unlock()
	return f.fetch(ctx, t, c, b)
}

func (f *fakeConn) CommentTree(_ context.Context, postID, sub string, _ *slog.Logger) (model.FetchResult, error) {
	f.mu.Lock()
	f.trees = append(f.trees, postID)
	f.mu.Unlock()
	return f.tree(postID, sub)
}

func (f *fakeConn) PostsByIDs(_ context.Context, names []string, _ *slog.Logger) (model.FetchResult, error) {
	f.mu.Lock()
	f.idCalls = append(f.idCalls, names)
	f.mu.Unlock()
	return f.byIDs(names)
}

func (f *fakeConn) RefreshVideos(_ context.Context, ids []string, _ *slog.Logger) (model.FetchResult, []string, error) {
	f.refreshIDs = append(f.refreshIDs, ids)
	return f.refreshV(ids)
}

func (f *fakeConn) RefreshComments(_ context.Context, ids []string, _ *slog.Logger) (model.FetchResult, []string, error) {
	f.refreshIDs = append(f.refreshIDs, ids)
	if f.refreshC == nil {
		return model.FetchResult{}, nil, nil
	}
	return f.refreshC(ids)
}

func (f *fakeConn) BaseURL() string { return f.base }

type env struct {
	ctx    context.Context
	d      *Deps
	col    *collectDeps
	client *Client
}

// newEnv returns deps on a fresh database with the given fake connectors
// and DB-backed gates (real clock).
func newEnv(t *testing.T, reg connectors.Registry) *env {
	t.Helper()
	pool := testdb.New(t, false)
	cfg := config.Default()
	cfg.Env.AuthorHashSalt = testSalt
	cfg.Env.ContactEmail = "ops@example.com"
	d := &Deps{Cfg: cfg, Pool: pool, Log: slog.New(slog.DiscardHandler), Extra: map[string]any{}}
	store := ratelimit.DBStore{Q: pool}
	d.Extra[ExtraGates] = ratelimit.NewGates(cfg, ratelimit.GateOptions{Quota: store, Breakers: store})
	if reg != nil {
		d.Extra[ExtraConnectors] = reg
	}
	col, err := collectFrom(d)
	if err != nil {
		t.Fatal(err)
	}
	client, err := InsertOnlyClient(pool)
	if err != nil {
		t.Fatal(err)
	}
	return &env{ctx: context.Background(), d: d, col: col, client: client}
}

func (e *env) target(t *testing.T, p model.Platform, kind, value string) model.Target {
	t.Helper()
	tg, _, err := db.CreateTarget(e.ctx, e.d.Pool, db.NewTarget{Platform: string(p), Kind: kind, Value: value})
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

// launch starts a manual run for the given targets and returns the fetch
// args of its crawl jobs, in target order.
func (e *env) launch(t *testing.T, ids ...int64) (db.Run, []FetchArgs) {
	t.Helper()
	run, _, err := LaunchRun(e.ctx, e.client, e.d, LaunchOpts{Trigger: model.TriggerManual, TargetIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := db.ListCrawlJobs(e.ctx, e.d.Pool, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []FetchArgs
	for _, j := range jobs {
		tg, err := db.GetTarget(e.ctx, e.d.Pool, j.TargetID)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, FetchArgs{RunID: run.ID, TargetID: j.TargetID, CrawlJobID: j.ID, Platform: tg.Platform, Trigger: run.Trigger})
	}
	return run, out
}

func job[T river.JobArgs](args T, attempt, maxAttempts int) *river.Job[T] {
	return &river.Job[T]{JobRow: &rivertype.JobRow{ID: 1, Attempt: attempt, MaxAttempts: maxAttempts, Kind: args.Kind()}, Args: args}
}

func (e *env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.d.Pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *env) crawlJob(t *testing.T, id int64) db.CrawlJob {
	t.Helper()
	j, err := db.GetCrawlJob(e.ctx, e.d.Pool, id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func ptrTime(t time.Time) *time.Time { return &t }
