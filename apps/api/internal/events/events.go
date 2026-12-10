// Package events publishes crawl progress on the Postgres channel
// crawl_events with pg_notify. Publishing inside a transaction delivers the
// event only if the transaction commits.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"food-pulse/api/internal/db"
)

// Channel is the LISTEN/NOTIFY channel name.
const Channel = "crawl_events"

// Event types.
const (
	TypeRunStatus = "run_status"
	TypeJobStatus = "job_status"
	TypeCounters  = "counters"
	TypeQuota     = "quota"
	TypeBreaker   = "breaker"
	TypeLLM       = "llm"
)

// Event is the JSON payload sent on Channel. Keep it small: Postgres limits a
// NOTIFY payload to just under 8000 bytes.
type Event struct {
	Type         string         `json:"type"`
	RunID        int64          `json:"run_id,omitempty"`
	JobID        int64          `json:"job_id,omitempty"` // crawl_jobs.id
	TargetID     int64          `json:"target_id,omitempty"`
	Platform     string         `json:"platform,omitempty"`
	Status       string         `json:"status,omitempty"`
	ItemsNew     int            `json:"items_new,omitempty"`
	ItemsUpdated int            `json:"items_updated,omitempty"`
	QuotaUsed    int            `json:"quota_used,omitempty"`
	Error        string         `json:"error,omitempty"`
	Data         map[string]any `json:"data,omitempty"`
	At           time.Time      `json:"at"`
}

const maxPayload = 7900

// Publish sends ev with pg_notify on q (a pool or a transaction).
func Publish(ctx context.Context, q db.DBTX, ev Event) error {
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if len(b) > maxPayload {
		ev.Data = map[string]any{"truncated": true}
		if len(ev.Error) > 500 {
			ev.Error = ev.Error[:500]
		}
		if b, err = json.Marshal(ev); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, string(b)); err != nil {
		return fmt.Errorf("pg_notify: %w", err)
	}
	return nil
}
