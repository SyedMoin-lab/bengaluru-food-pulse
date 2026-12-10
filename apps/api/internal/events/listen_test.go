package events

import (
	"context"
	"testing"
	"time"

	"food-pulse/api/internal/testdb"
)

func TestHubFanOutAndSlowSubscriber(t *testing.T) {
	pool := testdb.New(t, false)
	h := NewHub(pool, nil)
	h.buffer = 2
	h.Start(context.Background())
	defer h.Stop()
	select {
	case <-h.Ready():
	case <-time.After(10 * time.Second):
		t.Fatal("not listening")
	}
	fast := h.Subscribe()
	slow := h.Subscribe()
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if err := Publish(ctx, pool, Event{Type: TypeCounters, RunID: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
		select {
		case m := <-fast.C:
			if m.RunID != int64(i+1) || m.Type != TypeCounters {
				t.Fatalf("fast got %+v", m)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("fast subscriber missed event %d", i)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for slow.Dropped() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("slow dropped %d, hub dropped %d", slow.Dropped(), h.Dropped())
		}
		time.Sleep(10 * time.Millisecond)
	}
	slow.Close()
	slow.Close() // idempotent
	if h.Subscribers() != 1 {
		t.Fatalf("subscribers %d", h.Subscribers())
	}
	h.Stop()
	if _, ok := <-fast.C; ok {
		t.Fatal("fast channel not closed on stop")
	}
	if s := h.Subscribe(); s != nil {
		if _, ok := <-s.C; ok {
			t.Fatal("subscription after stop is open")
		}
	}
}
