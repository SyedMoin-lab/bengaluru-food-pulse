package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"food-pulse/api/internal/events"
)

func readFrame(t *testing.T, br *bufio.Reader) map[string]string {
	t.Helper()
	f := map[string]string{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read frame: %v (partial %v)", err, f)
		}
		line = strings.TrimRight(line, "\n")
		if line == "" {
			if len(f) > 0 {
				return f
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			f["comment"] = strings.TrimSpace(line[1:])
			continue
		}
		k, v, _ := strings.Cut(line, ": ")
		f[k] = v
	}
}

func TestSSEStream(t *testing.T) {
	old := heartbeatEvery
	heartbeatEvery = 300 * time.Millisecond
	t.Cleanup(func() { heartbeatEvery = old })

	var hub *events.Hub
	e := newEnv(t, false, func(s *Server) {
		hub = events.NewHub(s.Pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.Hub = hub
	})
	hub.Start(context.Background())
	t.Cleanup(hub.Stop)
	select {
	case <-hub.Ready():
	case <-time.After(10 * time.Second):
		t.Fatal("hub never listened")
	}

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events?run_id=5", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("status %d headers %v", resp.StatusCode, resp.Header)
	}
	br := bufio.NewReader(resp.Body)
	if f := readFrame(t, br); f["comment"] != "connected" {
		t.Fatalf("first frame %v", f)
	}
	if hub.Subscribers() != 1 {
		t.Fatalf("subscribers %d", hub.Subscribers())
	}
	if err := events.Publish(e.ctx, e.pool, events.Event{Type: events.TypeJobStatus, RunID: 4, Status: "running"}); err != nil {
		t.Fatal(err)
	}
	if err := events.Publish(e.ctx, e.pool, events.Event{Type: events.TypeRunStatus, RunID: 5, Status: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	var f map[string]string
	for {
		f = readFrame(t, br)
		if f["comment"] == "heartbeat" && f["event"] == "" {
			continue
		}
		break
	}
	if f["event"] != "run_status" || f["id"] == "" {
		t.Fatalf("frame %v", f)
	}
	var ev events.Event
	if err := json.Unmarshal([]byte(f["data"]), &ev); err != nil || ev.RunID != 5 || ev.Status != "succeeded" {
		t.Fatalf("data %q: %+v %v", f["data"], ev, err)
	}
	// A heartbeat arrives while idle.
	if f := readFrame(t, br); f["comment"] != "heartbeat" {
		t.Fatalf("expected heartbeat, got %v", f)
	}
	// Client disconnect removes the subscriber.
	cancel()
	resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for hub.Subscribers() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("subscriber not cleaned up: %d", hub.Subscribers())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Hub shutdown ends open streams (so http.Server.Shutdown cannot hang).
	resp2, err := http.Get(e.ts.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	br2 := bufio.NewReader(resp2.Body)
	readFrame(t, br2)
	done := make(chan error, 1)
	go func() { _, err := io.ReadAll(br2); done <- err }()
	hub.Stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end after hub stop")
	}
}

func TestSSEUnavailableWithoutHub(t *testing.T) {
	e := newEnv(t, false)
	if st := e.do("GET", "/api/events", nil, nil); st != http.StatusServiceUnavailable {
		t.Fatalf("status %d", st)
	}
}
