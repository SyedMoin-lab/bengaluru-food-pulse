package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/connectors/arcticshift"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

// refetchGranularity rounds the 48h re-fetch time up so posts created in the
// same hour come due together and one /api/posts/ids request covers them.
const refetchGranularity = time.Hour

// refetchWindow bounds how far back the due-post query looks.
const refetchWindow = 7 * 24 * time.Hour

// RedditRefetchArgs re-fetches a post once, 48h after creation, for its final
// score. Unique per post. When it runs it re-fetches every post that is due
// (up to 100 per /api/posts/ids request) and marks them final, so the other
// posts' jobs find nothing to do.
type RedditRefetchArgs struct {
	PostItemID int64  `json:"post_item_id"`
	PostID     string `json:"post_id" river:"unique"` // t3_ fullname
	Subreddit  string `json:"subreddit"`
	RunID      int64  `json:"run_id,omitempty"`
}

func (RedditRefetchArgs) Kind() string { return "reddit_refetch" }

func ceilTo(t time.Time, step time.Duration) time.Time {
	r := t.Truncate(step)
	if r.Before(t) {
		r = r.Add(step)
	}
	return r
}

func metricString(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func isFoodPost(it model.FetchedItem) bool {
	return arcticshift.IsFoodRelated(metricString(it.Metrics, "subreddit"), metricString(it.Metrics, "flair"), it.Title, it.Body)
}

func refetchParams(d *Deps, it model.FetchedItem, itemID, runID int64, due time.Time) river.InsertManyParams {
	return river.InsertManyParams{
		Args: RedditRefetchArgs{PostItemID: itemID, PostID: it.ExternalID, Subreddit: metricString(it.Metrics, "subreddit"), RunID: runID},
		InsertOpts: &river.InsertOpts{
			Queue: QueueFetch, Priority: d.Cfg.Priorities.Backfill, MaxAttempts: 5, ScheduledAt: due,
			UniqueOpts: river.UniqueOpts{ByArgs: true},
		},
	}
}

func commentTreeParams(d *Deps, it model.FetchedItem, itemID, runID int64) river.InsertManyParams {
	return river.InsertManyParams{
		Args: RedditCommentTreeArgs{PostItemID: itemID, PostID: it.ExternalID, Subreddit: metricString(it.Metrics, "subreddit"), RunID: runID},
		InsertOpts: &river.InsertOpts{
			Queue: QueueFetch, Priority: d.Cfg.Priorities.Backfill, MaxAttempts: 5,
			UniqueOpts: river.UniqueOpts{ByArgs: true},
		},
	}
}

// followUpsFor returns the platform's follow-up jobs for a stored batch.
// Reddit: each newly inserted post gets one 48h re-fetch job (at
// created_utc + 48h, rounded up to the hour). Posts fetched when already 48h
// old are final already; if food related they get their comment-tree job
// right away. Comment trees are otherwise enqueued by the re-fetch, so a
// food post's tree is read once, after the discussion has settled.
func followUpsFor(d *Deps, p model.Platform, runID int64, now time.Time) func([]persistedItem) []river.InsertManyParams {
	if p != model.Reddit {
		return nil
	}
	after := d.Cfg.ArcticShift.RefetchAfter.Duration
	return func(items []persistedItem) []river.InsertManyParams {
		var out []river.InsertManyParams
		for _, pi := range items {
			it := pi.In
			if !pi.Res.Inserted || it.Kind != model.ItemPost {
				continue
			}
			_, final := it.Metrics["final_at"]
			if final || it.PublishedAt == nil {
				if isFoodPost(it) {
					out = append(out, commentTreeParams(d, it, pi.Res.ID, runID))
				}
				continue
			}
			due := ceilTo(it.PublishedAt.Add(after), refetchGranularity)
			if due.Before(now) {
				due = now
			}
			out = append(out, refetchParams(d, it, pi.Res.ID, runID, due))
		}
		return out
	}
}

type redditRefetchWorker struct {
	river.WorkerDefaults[RedditRefetchArgs]
	d   *Deps
	col *collectDeps
	// client is set by tests; nil means the River client from the work context.
	client *Client
}

func (w *redditRefetchWorker) Timeout(*river.Job[RedditRefetchArgs]) time.Duration {
	return 15 * time.Minute
}

func (w *redditRefetchWorker) Work(ctx context.Context, job *river.Job[RedditRefetchArgs]) error {
	a := job.Args
	d := w.d
	log := d.Log.With("run_id", a.RunID, "river_job_id", job.ID, "platform", string(model.Reddit), "target", a.Subreddit,
		"post", a.PostID, "job_kind", a.Kind())
	client, err := workerClient(ctx, w.client)
	if err != nil {
		return err
	}
	arch, err := w.col.archive()
	if err != nil {
		return river.JobCancel(err)
	}
	final, err := db.RedditPostFinal(ctx, d.Pool, a.PostItemID)
	if errors.Is(err, pgx.ErrNoRows) {
		log.Info("post no longer stored; nothing to re-fetch")
		return nil
	}
	if err != nil {
		return err
	}
	if final {
		log.Debug("post already re-fetched in an earlier batch")
		return nil
	}
	now := time.Now()
	after := d.Cfg.ArcticShift.RefetchAfter.Duration
	due, err := db.RedditPostsDueForRefetch(ctx, d.Pool, now.Add(-after), now.Add(-after-refetchWindow), arcticshift.IDsPerRequest-1)
	if err != nil {
		return err
	}
	byID := map[int64]bool{}
	var itemIDs []int64
	var names []string
	for _, r := range due {
		byID[r.ItemID] = true
		itemIDs, names = append(itemIDs, r.ItemID), append(names, r.ExternalID)
	}
	if !byID[a.PostItemID] {
		itemIDs, names = append(itemIDs, a.PostItemID), append(names, a.PostID)
	}
	res, err := arch.PostsByIDs(ctx, names, log)
	if err != nil {
		return snoozeOrFail(err, log)
	}
	var runID *int64
	if a.RunID > 0 {
		runID = &a.RunID
	}
	var out persistOutput
	err = pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		var err error
		out, err = persistBatch(ctx, tx, client, d, persistInput{
			// A re-fetch is not a new discovery path: no item_sources rows.
			Platform: model.Reddit, Result: res, RunID: runID, NoSources: true,
			FollowUps: func(items []persistedItem) []river.InsertManyParams {
				var p []river.InsertManyParams
				for _, pi := range items {
					if pi.In.Kind == model.ItemPost && isFoodPost(pi.In) {
						p = append(p, commentTreeParams(d, pi.In, pi.Res.ID, a.RunID))
					}
				}
				return p
			},
		})
		if err != nil {
			return err
		}
		return db.MarkRedditFinal(ctx, tx, itemIDs, now)
	})
	if err != nil {
		return snoozeOrFail(err, log)
	}
	log.Info("reddit 48h re-fetch done", "posts_due", len(names), "returned", len(res.Items), "requests", res.Requests,
		"updated", out.Updated, "comment_tree_jobs", out.FollowUpJobs)
	return nil
}

// snoozeOrFail turns blocked errors into a snooze and permanent errors into
// a cancelled job; everything else is retried by River.
func snoozeOrFail(err error, log interface{ Warn(string, ...any) }) error {
	if blk, ok := ratelimit.AsBlocked(err); ok {
		wait := min(blk.Wait(time.Now()), maxSnooze)
		log.Warn("blocked; snoozing", "until", blk.Until, "kind", blk.Kind, "reason", blk.Reason)
		return river.JobSnooze(wait)
	}
	if errors.Is(err, ErrBlocked) {
		return river.JobSnooze(blockedSnooze)
	}
	if connectors.IsPermanent(err) || errors.Is(err, connectors.ErrNotConfigured) {
		return river.JobCancel(err)
	}
	return err
}
