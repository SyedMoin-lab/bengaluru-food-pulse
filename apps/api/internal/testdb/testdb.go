// Package testdb gives tests a fresh, migrated Postgres database.
//
// It connects with TEST_DATABASE_URL (a role that may CREATE DATABASE),
// creates pulse_test_<random>, runs every migration, and drops it when the
// test ends. Tests are skipped when TEST_DATABASE_URL is unset, so
// `go test ./...` still passes on a machine without Postgres.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"bengaluru-food-pulse/api/internal/db"
)

// URL returns TEST_DATABASE_URL, loading a repo .env if present.
func URL() string {
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	for _, p := range []string{".env", "../.env", "../../.env", "../../../.env", "../../../../.env"} {
		if m, err := godotenv.Read(p); err == nil && m["TEST_DATABASE_URL"] != "" {
			return m["TEST_DATABASE_URL"]
		}
	}
	return ""
}

// New returns a pool on a new migrated database. With seed=true the regions,
// targets and prices seeds are loaded too.
func New(t testing.TB, seed bool) *pgxpool.Pool {
	t.Helper()
	admin := URL()
	if admin == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect TEST_DATABASE_URL: %v", err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "pulse_test_" + hex.EncodeToString(b)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		conn.Close(ctx)
		t.Fatalf("create test database: %v", err)
	}
	conn.Close(ctx)

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	u.Path = "/" + name
	pool, err := db.Open(ctx, u.String())
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		dctx, dcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dcancel()
		c, err := pgx.Connect(dctx, admin)
		if err != nil {
			t.Logf("drop test database %s: %v", name, err)
			return
		}
		defer c.Close(dctx)
		if _, err := c.Exec(dctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("drop test database %s: %v", name, err)
		}
	})

	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := db.Migrate(ctx, pool, quiet); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	if seed {
		if _, err := db.Seed(ctx, pool); err != nil {
			t.Fatalf("seed test database: %v", err)
		}
	}
	return pool
}
