package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/testdb"
)

// TestServeHealthAndGracefulShutdown starts the full server (River + HTTP) on
// a test database, checks /health, cancels the context (what SIGINT/SIGTERM
// do) and requires serve to return cleanly.
func TestServeHealthAndGracefulShutdown(t *testing.T) {
	pool := testdb.New(t, true)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	cfg := config.Default()
	cfg.Schedule.Enabled = false
	cfg.Env = config.Env{HTTPAddr: addr, AuthorHashSalt: "test", LLMDailyCapUSD: 0.5}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, pool, log) }()

	var body string
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := http.Get(fmt.Sprintf("http://%s/health", addr))
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				body = string(b)
				break
			}
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("server never became healthy: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !strings.Contains(body, `"ok":true`) {
		t.Fatalf("health body = %s, want db ok", body)
	}

	// An open SSE stream must not hold up shutdown.
	sse, err := http.Get(fmt.Sprintf("http://%s/api/events", addr))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer sse.Body.Close()
	if sse.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("events status %d", sse.StatusCode)
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned error on shutdown: %v", err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("serve did not shut down within 45s")
	}
	if d := time.Since(start); d > 25*time.Second {
		t.Fatalf("shutdown took %s with an open SSE stream", d)
	}
	if _, err := http.Get(fmt.Sprintf("http://%s/health", addr)); err == nil {
		t.Fatal("server still accepting connections after shutdown")
	}
}
