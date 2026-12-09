package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
)

func redditPost(id, title string, created time.Time, final bool) model.FetchedItem {
	m := map[string]any{"subreddit": "bangalore", "score": 1}
	if final {
		m["final_at"] = time.Now().UTC().Format(time.RFC3339)
	}
	return model.FetchedItem{Platform: model.Reddit, ExternalID: id, Kind: model.ItemPost, Title: title, Body: "body",
		AuthorHandle: "u_" + id, PublishedAt: &created, Metrics: m, DiscoveredVia: model.ViaRedditListing,
		Query: "bangalore", SourceURL: asBase + "/api/posts/search?subreddit=bangalore"}
}

func TestFollowUpsForReddit(t *testing.T) {
	d := &Deps{Cfg: config.Default()}
	now := time.Date(2026, 12, 9, 10, 20, 0, 0, time.UTC)
	fresh := redditPost("t3_a", "Best biryani?", now.Add(-time.Hour), false)
	oldFood := redditPost("t3_b", "Dosa recommendations", now.Add(-72*time.Hour), true)
	oldOther := redditPost("t3_c", "Traffic", now.Add(-72*time.Hour), true)
	comment := model.FetchedItem{Platform: model.Reddit, ExternalID: "t1_x", Kind: model.ItemComment}
	items := []persistedItem{
		{In: fresh, Res: db.ItemUpsertResult{ID: 1, Inserted: true}},
		{In: oldFood, Res: db.ItemUpsertResult{ID: 2, Inserted: true}},
		{In: oldOther, Res: db.ItemUpsertResult{ID: 3, Inserted: true}},
		{In: comment, Res: db.ItemUpsertResult{ID: 4, Inserted: true}},
		{In: redditPost("t3_d", "Seen before", now.Add(-time.Hour), false), Res: db.ItemUpsertResult{ID: 5}},
	}
	out := followUpsFor(d, model.Reddit, 9, now)(items)
	if len(out) != 2 {
		t.Fatalf("follow-ups %d", len(out))
	}
	re, ok := out[0].Args.(RedditRefetchArgs)
	if !ok || re.PostID != "t3_a" || re.PostItemID != 1 || re.RunID != 9 {
		t.Fatalf("refetch %+v", out[0].Args)
	}
	if want := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC); !out[0].InsertOpts.ScheduledAt.Equal(want) {
		t.Fatalf("refetch at %v, want %v (created + 48h rounded up to the hour)", out[0].InsertOpts.ScheduledAt, want)
	}
	if out[0].InsertOpts.Queue != QueueFetch || out[0].InsertOpts.Priority != 4 || !out[0].InsertOpts.UniqueOpts.ByArgs {
		t.Fatalf("refetch opts %+v", out[0].InsertOpts)
	}
	ct, ok := out[1].Args.(RedditCommentTreeArgs)
	if !ok || ct.PostID != "t3_b" {
		t.Fatalf("comment tree %+v", out[1].Args)
	}
	if followUpsFor(d, model.Instagram, 9, now) != nil {
		t.Fatal("instagram has no reddit follow-ups")
	}
}

func TestRedditRefetchBatchesDuePostsOnce(t *testing.T) {
	fc := &fakeConn{platform: model.Reddit}
	created := time.Now().Add(-50 * time.Hour).UTC().Truncate(time.Second)
	posts := map[string]model.FetchedItem{
		"t3_a": redditPost("t3_a", "Best biryani in town", created, false),
		"t3_b": redditPost("t3_b", "Traffic again", created.Add(time.Minute), false),
		"t3_c": redditPost("t3_c", "Cafe with filter coffee", created.Add(2*time.Minute), false),
	}
	fc.byIDs = func(names []string) (model.FetchResult, error) {
		res := model.FetchResult{Payloads: []model.RawPayload{{URL: asBase + "/api/posts/ids?ids=a,b,c", Body: []byte(`{"data":[]}`), HTTPStatus: 200, FetchedAt: time.Now()}}, Requests: 1}
		for _, n := range names {
			if p, ok := posts[n]; ok && n != "t3_b" { // t3_b was removed from the archive
				p.Metrics = map[string]any{"subreddit": "bangalore", "score": 99, "final_at": time.Now().UTC().Format(time.RFC3339)}
				res.Items = append(res.Items, p)
			}
		}
		return res, nil
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	ids := map[string]int64{}
	for _, id := range []string{"t3_a", "t3_b", "t3_c"} {
		err := pgx.BeginFunc(e.ctx, e.d.Pool, func(tx pgx.Tx) error {
			out, err := persistBatch(e.ctx, tx, e.client, e.d, persistInput{Platform: model.Reddit,
				Result: model.FetchResult{Items: []model.FetchedItem{posts[id]}}})
			if err == nil {
				ids[id] = out.Items[0].Res.ID
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	w := &redditRefetchWorker{d: e.d, col: e.col, client: e.client}
	if err := w.Work(e.ctx, job(RedditRefetchArgs{PostItemID: ids["t3_a"], PostID: "t3_a", Subreddit: "bangalore"}, 1, 5)); err != nil {
		t.Fatal(err)
	}
	if len(fc.idCalls) != 1 || len(fc.idCalls[0]) != 3 {
		t.Fatalf("posts/ids calls %v", fc.idCalls)
	}
	for id, itemID := range ids {
		final, err := db.RedditPostFinal(e.ctx, e.d.Pool, itemID)
		if err != nil || !final {
			t.Fatalf("%s not final (err %v)", id, err)
		}
	}
	if n := e.count(t, `SELECT (metrics->>'score')::int FROM items WHERE external_id='t3_a'`); n != 99 {
		t.Fatalf("score not refreshed: %d", n)
	}
	// Food posts get their comment tree now; the traffic post does not.
	if n := e.count(t, `SELECT count(*) FROM river_job WHERE kind='reddit_comment_tree'`); n != 2 {
		t.Fatalf("comment tree jobs %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM item_sources WHERE source_url LIKE '%/api/posts/ids%'`); n != 0 {
		t.Fatalf("re-fetch wrote item_sources: %d", n)
	}
	// The other posts' jobs find nothing to do.
	if err := w.Work(e.ctx, job(RedditRefetchArgs{PostItemID: ids["t3_c"], PostID: "t3_c"}, 1, 5)); err != nil {
		t.Fatal(err)
	}
	if len(fc.idCalls) != 1 {
		t.Fatal("already-final post re-fetched")
	}
	// A deleted post is a no-op.
	if err := w.Work(e.ctx, job(RedditRefetchArgs{PostItemID: 999999, PostID: "t3_zz"}, 1, 5)); err != nil {
		t.Fatal(err)
	}
}

func TestCommentTreeWorker(t *testing.T) {
	fc := &fakeConn{platform: model.Reddit}
	fc.tree = func(postID, sub string) (model.FetchResult, error) {
		src := asBase + "/api/comments/tree?link_id=" + postID
		at := time.Now().Add(-time.Hour)
		mk := func(id string, depth int) model.FetchedItem {
			return model.FetchedItem{Platform: model.Reddit, ExternalID: id, Kind: model.ItemComment, ParentExternalID: postID,
				Body: "Try " + id, AuthorHandle: "user_" + id, PublishedAt: &at, Metrics: map[string]any{"depth": depth},
				DiscoveredVia: model.ViaRedditCommentTree, Query: sub, SourceURL: src}
		}
		return model.FetchResult{Items: []model.FetchedItem{mk("t1_x", 0), mk("t1_y", 1)}, Requests: 1, Pages: 1,
			Payloads: []model.RawPayload{{URL: src, Body: []byte(`{"data":[]}`), HTTPStatus: 200, FetchedAt: time.Now()}}}, nil
	}
	e := newEnv(t, connectors.Registry{model.Reddit: fc})
	var postID int64
	err := pgx.BeginFunc(e.ctx, e.d.Pool, func(tx pgx.Tx) error {
		out, err := persistBatch(e.ctx, tx, e.client, e.d, persistInput{Platform: model.Reddit,
			Result: model.FetchResult{Items: []model.FetchedItem{redditPost("t3_p", "Best dosa", time.Now().Add(-50*time.Hour), true)}}})
		if err == nil {
			postID = out.Items[0].Res.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &commentTreeWorker{d: e.d, col: e.col, client: e.client}
	if err := w.Work(e.ctx, job(RedditCommentTreeArgs{PostItemID: postID, PostID: "t3_p", Subreddit: "bangalore"}, 1, 5)); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM items WHERE kind='comment' AND parent_item_id=$1`, postID); n != 2 {
		t.Fatalf("comments under post %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM item_sources WHERE discovered_via='reddit_comment_tree' AND parent_item_id=$1`, postID); n != 2 {
		t.Fatalf("comment tree sources %d", n)
	}
	if used, _ := e.col.gates[model.Reddit].Used(context.Background(), db.MetricCommentTrees); used != 1 {
		t.Fatalf("comment_trees used %d", used)
	}

	// At the daily cap the job snoozes until the next IST midnight without a request.
	if _, err := db.AddQuota(e.ctx, e.d.Pool, e.d.Cfg.Day(time.Now()), "reddit", db.MetricCommentTrees, 299, 0); err != nil {
		t.Fatal(err)
	}
	err = w.Work(e.ctx, job(RedditCommentTreeArgs{PostItemID: postID, PostID: "t3_q", Subreddit: "bangalore"}, 1, 5))
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration <= 0 || snooze.Duration > 24*time.Hour {
		t.Fatalf("want snooze at cap, got %v", err)
	}
	if len(fc.trees) != 1 {
		t.Fatalf("tree requests %d", len(fc.trees))
	}
}
