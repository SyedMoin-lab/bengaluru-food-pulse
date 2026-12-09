package jobs

import (
	"time"

	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/model"
)

// Queue names.
const (
	QueueFetch   = "fetch"   // Arctic Shift and Instagram requests (rate-limited per platform)
	QueueProcess = "process" // clean, hash, dedup, match restaurants
	QueueScore   = "score"   // LLM resolution and extraction, scoring, reasoning
)

// FetchQueue maps a platform to its fetch queue.
func FetchQueue(model.Platform) string { return QueueFetch }

// FetchArgs fetches one target for one run. Only TargetID takes part in the
// uniqueness hash, so one target is fetched at most once per clock hour
// regardless of which run asked.
type FetchArgs struct {
	RunID      int64          `json:"run_id"`
	TargetID   int64          `json:"target_id" river:"unique"`
	CrawlJobID int64          `json:"crawl_job_id"`
	Platform   model.Platform `json:"platform"`
	Trigger    string         `json:"trigger"`
	// MaxPages / MaxItems override the target budget for this run (prompt
	// plans and the "1 page per subreddit" test). Zero means the target budget.
	MaxPages int `json:"max_pages,omitempty"`
	MaxItems int `json:"max_items,omitempty"`
	// Query overrides the target value for prompt-plan searches (optional).
	DateFrom *time.Time `json:"date_from,omitempty"`
}

func (FetchArgs) Kind() string { return "fetch_target" }

// FetchInsertOpts picks queue, priority and the per-hour uniqueness.
func FetchInsertOpts(p model.Platform, priority int) *river.InsertOpts {
	return &river.InsertOpts{
		Queue:       FetchQueue(p),
		Priority:    priority,
		MaxAttempts: 6,
		UniqueOpts:  river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour},
	}
}

// ProcessItemArgs runs the processing pipeline for one item version.
// Unique by (item_id, version) so a re-enqueue of the same version is a no-op.
type ProcessItemArgs struct {
	ItemID  int64 `json:"item_id" river:"unique"`
	Version int   `json:"version" river:"unique"`
	RunID   int64 `json:"run_id,omitempty"`
}

func (ProcessItemArgs) Kind() string { return "process_item" }

func (ProcessItemArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       QueueProcess,
		Priority:    3,
		MaxAttempts: 5,
		UniqueOpts:  river.UniqueOpts{ByArgs: true},
	}
}
