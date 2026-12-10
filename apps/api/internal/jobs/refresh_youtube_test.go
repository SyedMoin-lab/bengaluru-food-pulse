package jobs

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

const ytBase = "https://www.googleapis.com/youtube/v3"

func ytVideo(id string) model.FetchedItem {
	at := time.Now().Add(-40 * 24 * time.Hour)
	return model.FetchedItem{Platform: model.YouTube, ExternalID: id, Kind: model.ItemVideo, Title: "Video " + id,
		Body: "desc", AuthorHandle: "UCchan", PublishedAt: &at, Metrics: map[string]any{"views": 10},
		URL: "https://www.youtube.com/watch?v=" + id, DiscoveredVia: model.ViaYTChannelPlaylist, Query: "UCchan",
		SourceURL: ytBase + "/playlistItems?part=contentDetails,snippet&playlistId=UUchan&key=SECRET"}
}

// seedYouTube stores videos (and a comment on v_gone) with their snapshot,
// then backdates refreshed_at per item.
func seedYouTube(t *testing.T, e *env, ages map[string]time.Duration) {
	t.Helper()
	items := []model.FetchedItem{}
	for id := range ages {
		if id == "c_gone" {
			continue
		}
		items = append(items, ytVideo(id))
	}
	cAt := time.Now().Add(-40 * 24 * time.Hour)
	items = append(items, model.FetchedItem{Platform: model.YouTube, ExternalID: "c_gone", Kind: model.ItemComment,
		ParentExternalID: "v_gone", Body: "nice", AuthorHandle: "UCviewer", PublishedAt: &cAt,
		DiscoveredVia: model.ViaYTChannelPlaylist, SourceURL: ytBase + "/commentThreads?part=snippet&videoId=v_gone"})
	res := model.FetchResult{Items: items, Payloads: []model.RawPayload{{
		URL: ytBase + "/videos?id=v_ok,v_gone&key=SECRET", Body: []byte(`{"items":[1]}`), HTTPStatus: 200,
		FetchedAt: time.Now().Add(-40 * 24 * time.Hour)}}}
	err := pgx.BeginFunc(e.ctx, e.d.Pool, func(tx pgx.Tx) error {
		_, err := persistBatch(e.ctx, tx, e.client, e.d, persistInput{Platform: model.YouTube, Result: res})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for id, age := range ages {
		if _, err := e.d.Pool.Exec(e.ctx, `UPDATE items SET refreshed_at = now() - make_interval(secs => $2) WHERE external_id = $1`,
			id, age.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRefreshYouTubeRefreshesAndDeletes(t *testing.T) {
	fc := &fakeConn{platform: model.YouTube, base: ytBase}
	fc.refreshV = func(ids []string) (model.FetchResult, []string, error) {
		var res model.FetchResult
		var missing []string
		for _, id := range ids {
			if id == "v_gone" {
				missing = append(missing, id)
				continue
			}
			v := ytVideo(id)
			v.Metrics = map[string]any{"views": 500}
			res.Items = append(res.Items, v)
		}
		res.Payloads = []model.RawPayload{{URL: ytBase + "/videos?id=x&key=SECRET", Body: []byte(`{"items":[2]}`), HTTPStatus: 200, FetchedAt: time.Now()}}
		return res, missing, nil
	}
	e := newEnv(t, connectors.Registry{model.YouTube: fc})
	seedYouTube(t, e, map[string]time.Duration{
		"v_ok":    26 * 24 * time.Hour, // stale: refreshed
		"v_gone":  26 * 24 * time.Hour, // stale and removed on YouTube: deleted with its comment
		"v_fresh": 2 * 24 * time.Hour,  // untouched
		"c_gone":  2 * 24 * time.Hour,
	})
	if n := e.count(t, `SELECT count(*) FROM snapshots WHERE url LIKE '%key=%'`); n != 0 {
		t.Fatal("snapshot url kept the API key")
	}

	st, err := RefreshYouTube(e.ctx, e.client, e.d, e.col, time.Now(), e.d.Log)
	if err != nil {
		t.Fatal(err)
	}
	if st.Refreshed != 1 || st.DeletedMissing != 2 || st.Blocked != "" {
		t.Fatalf("stats %+v", st)
	}
	if len(fc.refreshIDs) == 0 || len(fc.refreshIDs[0]) != 2 {
		t.Fatalf("refresh ids %v", fc.refreshIDs)
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE external_id IN ('v_gone','c_gone')`); n != 0 {
		t.Fatal("removed video or its comment still stored")
	}
	if n := e.count(t, `SELECT (metrics->>'views')::int FROM items WHERE external_id='v_ok'`); n != 500 {
		t.Fatalf("views not refreshed: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE external_id='v_ok' AND refreshed_at > now() - interval '1 minute'`); n != 1 {
		t.Fatal("refreshed_at not updated")
	}
	// The 40-day-old snapshot that held the removed video is gone.
	if n := e.count(t, `SELECT count(*) FROM snapshots WHERE fetched_at < now() - interval '30 days'`); n != 0 {
		t.Fatalf("old snapshots left: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE platform='youtube'`); n != 2 {
		t.Fatalf("youtube items left %d", n)
	}
}

func TestRefreshYouTubeExpiresWhatCannotBeRefreshed(t *testing.T) {
	// Blocked connector (quota): nothing refreshed, items past 30 days deleted.
	fc := &fakeConn{platform: model.YouTube, base: ytBase}
	fc.refreshV = func([]string) (model.FetchResult, []string, error) {
		return model.FetchResult{}, nil, &ratelimit.BlockedError{Platform: "youtube", Kind: ratelimit.KindQuota,
			Until: time.Now().Add(time.Hour), Reason: "daily units cap"}
	}
	e := newEnv(t, connectors.Registry{model.YouTube: fc})
	seedYouTube(t, e, map[string]time.Duration{
		"v_old":  31 * 24 * time.Hour,
		"v_ok":   27 * 24 * time.Hour,
		"c_gone": 31 * 24 * time.Hour,
	})
	st, err := RefreshYouTube(e.ctx, e.client, e.d, e.col, time.Now(), e.d.Log)
	if err != nil {
		t.Fatal(err)
	}
	if st.Blocked == "" || st.DeletedExpired < 2 {
		t.Fatalf("stats %+v", st)
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE external_id IN ('v_old','c_gone')`); n != 0 {
		t.Fatal("expired items kept")
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE external_id='v_ok'`); n != 1 {
		t.Fatal("item inside the 30 days deleted")
	}

	// Without a YouTube connector at all (no key) expiry still runs.
	e2 := newEnv(t, connectors.Registry{})
	seedYouTube(t, e2, map[string]time.Duration{"v_old": 31 * 24 * time.Hour, "c_gone": time.Hour})
	st2, err := RefreshYouTube(e2.ctx, e2.client, e2.d, e2.col, time.Now(), e2.d.Log)
	if err != nil || st2.DeletedExpired != 1 {
		t.Fatalf("no connector: %+v %v", st2, err)
	}
}

func TestYouTubeRefreshWorkerRuns(t *testing.T) {
	e := newEnv(t, connectors.Registry{})
	w := &youtubeRefreshWorker{d: e.d, col: e.col, client: e.client}
	if err := w.Work(e.ctx, job(YouTubeRefreshArgs{}, 1, 3)); err != nil {
		t.Fatal(err)
	}
	opts := YouTubeRefreshArgs{}.InsertOpts()
	if opts.Queue != QueueFetchYouTube || opts.UniqueOpts.ByPeriod != 12*time.Hour {
		t.Fatalf("opts %+v", opts)
	}
}
