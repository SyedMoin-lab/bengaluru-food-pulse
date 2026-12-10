package jobs

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

// YouTubeRefreshArgs is the daily YouTube API policy job: re-fetch stored
// videos and comments before their data is 30 days old and delete what
// cannot be refreshed (removed on YouTube, or not refreshed within
// youtube.max_data_age). It also deletes YouTube API snapshots older than
// max_data_age.
type YouTubeRefreshArgs struct{}

func (YouTubeRefreshArgs) Kind() string { return "youtube_refresh" }

func (YouTubeRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueFetchYouTube, Priority: 2, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByPeriod: 12 * time.Hour}}
}

const (
	refreshBatch      = 50 // videos.list / comments.list ids per call
	refreshMaxBatches = 100
	expireBatch       = 1000
)

type youtubeRefreshWorker struct {
	river.WorkerDefaults[YouTubeRefreshArgs]
	d   *Deps
	col *collectDeps
	// client is set by tests; nil means the River client from the work context.
	client *Client
}

func (w *youtubeRefreshWorker) Timeout(*river.Job[YouTubeRefreshArgs]) time.Duration {
	return 30 * time.Minute
}

// RefreshStats reports one refresh pass.
type RefreshStats struct {
	Refreshed       int   `json:"refreshed"`
	DeletedMissing  int64 `json:"deleted_missing"`
	DeletedExpired  int64 `json:"deleted_expired"`
	SnapshotsPurged int64 `json:"snapshots_purged"`
	Blocked         string
}

func (w *youtubeRefreshWorker) Work(ctx context.Context, job *river.Job[YouTubeRefreshArgs]) error {
	log := w.d.Log.With("river_job_id", job.ID, "platform", string(model.YouTube), "job_kind", "youtube_refresh")
	client, err := workerClient(ctx, w.client)
	if err != nil {
		return err
	}
	st, err := RefreshYouTube(ctx, client, w.d, w.col, time.Now(), log)
	if err != nil {
		return err
	}
	log.Info("youtube refresh done", "refreshed", st.Refreshed, "deleted_missing", st.DeletedMissing,
		"deleted_expired", st.DeletedExpired, "snapshots_purged", st.SnapshotsPurged, "blocked", st.Blocked)
	return nil
}

func (c *collectDeps) youtube() (youtubeRefresher, bool) {
	r, ok := c.reg[model.YouTube].(youtubeRefresher)
	return r, ok
}

// RefreshYouTube runs one policy pass at `now`. Without a YouTube connector
// it only deletes expired data.
func RefreshYouTube(ctx context.Context, client *Client, d *Deps, col *collectDeps, now time.Time, log *slog.Logger) (RefreshStats, error) {
	var st RefreshStats
	cfg := d.Cfg.YouTube
	staleBefore := now.Add(-cfg.RefreshAfter.Duration)
	expireBefore := now.Add(-cfg.MaxDataAge.Duration)
	prefix := strings.TrimRight(cfg.BaseURL, "/")
	yt, ok := col.youtube()
	if ok {
		prefix = strings.TrimRight(yt.BaseURL(), "/")
	kinds:
		for _, kind := range []string{model.ItemVideo, model.ItemComment} {
			refresh := yt.RefreshVideos
			if kind == model.ItemComment {
				refresh = yt.RefreshComments
			}
			for range refreshMaxBatches {
				stale, err := db.StaleItems(ctx, d.Pool, string(model.YouTube), kind, staleBefore, refreshBatch)
				if err != nil {
					return st, err
				}
				if len(stale) == 0 {
					break
				}
				ids := make([]string, len(stale))
				byExt := map[string]int64{}
				for i, s := range stale {
					ids[i], byExt[s.ExternalID] = s.ExternalID, s.ID
				}
				res, missing, err := refresh(ctx, ids, log)
				if err != nil {
					if blk, ok := ratelimit.AsBlocked(err); ok {
						st.Blocked = blk.Reason
						log.Warn("youtube refresh blocked; expiring what cannot be refreshed", "until", blk.Until, "reason", blk.Reason)
						break kinds
					}
					log.Error("youtube refresh failed; expiring what cannot be refreshed", "kind", kind, "err", err)
					st.Blocked = err.Error()
					break kinds
				}
				err = pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
					if _, err := persistBatch(ctx, tx, client, d, persistInput{Platform: model.YouTube, Result: res, NoSources: true}); err != nil {
						return err
					}
					var gone []int64
					for _, ext := range missing {
						gone = append(gone, byExt[ext])
					}
					n, snaps, err := db.DeletePlatformItems(ctx, tx, string(model.YouTube), gone, prefix)
					st.DeletedMissing += n
					st.SnapshotsPurged += snaps
					return err
				})
				if err != nil {
					return st, err
				}
				st.Refreshed += len(res.Items)
				if len(res.Items) == 0 && len(missing) == 0 {
					break // nothing changed: avoid looping on the same rows
				}
			}
		}
	}
	for range refreshMaxBatches {
		ids, err := db.ExpiredItemIDs(ctx, d.Pool, string(model.YouTube), expireBefore, expireBatch)
		if err != nil {
			return st, err
		}
		if len(ids) == 0 {
			break
		}
		n, snaps, err := db.DeletePlatformItems(ctx, d.Pool, string(model.YouTube), ids, prefix)
		if err != nil {
			return st, err
		}
		st.DeletedExpired += n
		st.SnapshotsPurged += snaps
	}
	if prefix != "" {
		n, err := db.DeleteSnapshotsBefore(ctx, d.Pool, prefix, expireBefore)
		if err != nil {
			return st, err
		}
		st.SnapshotsPurged += n
	}
	return st, nil
}
