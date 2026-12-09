package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

// RedditCommentTreeArgs fetches one food-related post's comment tree from
// /api/comments/tree. It runs on the fetch_reddit queue, so the single Reddit
// worker and the shared Reddit gate (3s spacing, daily cap, breaker) cover
// it. Unique per post; at most cfg.ArcticShift.CommentTreesPerDay (300) per
// IST day, counted in quota_usage (reddit / comment_trees).
type RedditCommentTreeArgs struct {
	PostItemID int64  `json:"post_item_id"`
	PostID     string `json:"post_id" river:"unique"` // t3_ fullname
	Subreddit  string `json:"subreddit"`
	RunID      int64  `json:"run_id,omitempty"`
}

func (RedditCommentTreeArgs) Kind() string { return "reddit_comment_tree" }

type commentTreeWorker struct {
	river.WorkerDefaults[RedditCommentTreeArgs]
	d   *Deps
	col *collectDeps
	// client is set by tests; nil means the River client from the work context.
	client *Client
}

func (w *commentTreeWorker) Timeout(*river.Job[RedditCommentTreeArgs]) time.Duration {
	return 15 * time.Minute
}

func (w *commentTreeWorker) Work(ctx context.Context, job *river.Job[RedditCommentTreeArgs]) error {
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
	// The daily tree cap is checked before the request and counted after a
	// successful one, so a snoozed or retried job is not counted twice. The
	// single fetch_reddit worker makes check-then-count race free.
	gate := w.col.gates[model.Reddit]
	treeCap := int64(d.Cfg.ArcticShift.CommentTreesPerDay)
	if gate != nil && treeCap > 0 {
		used, err := gate.Used(ctx, db.MetricCommentTrees)
		if err != nil {
			return err
		}
		if used >= treeCap {
			now := gate.Clock().Now()
			return snoozeOrFail(&ratelimit.BlockedError{Platform: string(model.Reddit), Kind: ratelimit.KindQuota,
				Until:  ratelimit.NextMidnight(now, gate.Config().Location),
				Reason: fmt.Sprintf("daily comment-tree cap of %d reached", treeCap)}, log)
		}
	}
	res, err := arch.CommentTree(ctx, a.PostID, a.Subreddit, log)
	if err != nil {
		return snoozeOrFail(err, log)
	}
	if gate != nil {
		if err := gate.Spend(ctx, db.MetricCommentTrees, 1, 0); err != nil {
			return err
		}
	}
	var runID *int64
	if a.RunID > 0 {
		runID = &a.RunID
	}
	var out persistOutput
	err = pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		var err error
		out, err = persistBatch(ctx, tx, client, d, persistInput{Platform: model.Reddit, Result: res, RunID: runID})
		return err
	})
	if err != nil {
		return snoozeOrFail(err, log)
	}
	log.Info("reddit comment tree stored", "comments", len(res.Items), "new", out.New, "updated", out.Updated,
		"process_jobs", out.ProcessJobs, "requests", res.Requests)
	return nil
}
