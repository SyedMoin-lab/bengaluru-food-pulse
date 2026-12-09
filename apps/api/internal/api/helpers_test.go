package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/jobs"
	"bengaluru-food-pulse/api/internal/testdb"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	srv  *Server
	ts   *httptest.Server
}

func newEnv(t *testing.T, seed bool, mut ...func(*Server)) *env {
	t.Helper()
	pool := testdb.New(t, seed)
	cfg := config.Default()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	river, err := jobs.InsertOnlyClient(pool)
	if err != nil {
		t.Fatal(err)
	}
	deps := &jobs.Deps{Cfg: cfg, Pool: pool, Log: log, Extra: map[string]any{}}
	s := &Server{Cfg: cfg, Pool: pool, Log: log, River: river, Jobs: deps, Extra: deps.Extra}
	for _, m := range mut {
		m(s)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return &env{t: t, ctx: context.Background(), pool: pool, srv: s, ts: ts}
}

// do sends a request and decodes a JSON response into out (if non-nil).
func (e *env) do(method, path string, body any, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = bytes.NewBufferString(b)
		default:
			buf, _ := json.Marshal(b)
			rd = bytes.NewReader(buf)
		}
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("exec %s: %v", sql, err)
	}
}

func (e *env) id(sql string, args ...any) int64 {
	e.t.Helper()
	var id int64
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&id); err != nil {
		e.t.Fatalf("query %s: %v", sql, err)
	}
	return id
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }
