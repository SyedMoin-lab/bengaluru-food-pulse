package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

const testKey = "AIzaTESTKEY0123456789"

var ist = config.Default().Location()

// 10:00 IST Wednesday 9 Dec 2026 (= 20:30 PST on 8 Dec).
var now0 = time.Date(2026, 12, 9, 10, 0, 0, 0, ist)

type fakeVideo struct {
	ID        string
	Published time.Time
	Comments  int
}

// fakeYT serves channels, playlistItems, search, videos, commentThreads and
// comments from an in-memory, newest-first list of videos.
type fakeYT struct {
	mu        sync.Mutex
	videos    []fakeVideo
	disabled  map[string]bool // commentThreads -> 403 commentsDisabled
	reqs      []*http.Request
	override  func(w http.ResponseWriter, r *http.Request, n int) bool
	gone      map[string]bool // ids videos.list/comments.list no longer return
	keyErrors int
}

func (f *fakeYT) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	n := len(f.reqs)
	f.mu.Unlock()
	q := r.URL.Query()
	if q.Get("key") != testKey {
		f.keyErrors++
	}
	if f.override != nil && f.override(w, r, n) {
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	page := func(list []fakeVideo) ([]fakeVideo, string) {
		start := 0
		if tok := q.Get("pageToken"); tok != "" {
			start, _ = strconv.Atoi(strings.TrimPrefix(tok, "p"))
		}
		size, _ := strconv.Atoi(q.Get("maxResults"))
		end := min(len(list), start+size)
		next := ""
		if end < len(list) {
			next = fmt.Sprintf("p%d", end)
		}
		return list[start:end], next
	}
	switch r.URL.Path {
	case "/channels":
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{
			"id": "UCchan", "contentDetails": map[string]any{"relatedPlaylists": map[string]any{"uploads": "UUchan"}}}}})
	case "/playlistItems":
		items, next := page(f.videos)
		var out []any
		for _, v := range items {
			out = append(out, map[string]any{
				"snippet":        map[string]any{"publishedAt": v.Published.UTC().Format(time.RFC3339)},
				"contentDetails": map[string]any{"videoId": v.ID, "videoPublishedAt": v.Published.UTC().Format(time.RFC3339)},
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out, "nextPageToken": next})
	case "/search":
		after, _ := time.Parse(time.RFC3339, q.Get("publishedAfter"))
		var match []fakeVideo
		for _, v := range f.videos {
			if v.Published.After(after) {
				match = append(match, v)
			}
		}
		items, next := page(match)
		var out []any
		for _, v := range items {
			out = append(out, map[string]any{"id": map[string]any{"kind": "youtube#video", "videoId": v.ID},
				"snippet": map[string]any{"publishedAt": v.Published.UTC().Format(time.RFC3339)}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out, "nextPageToken": next})
	case "/videos":
		var out []any
		for _, id := range strings.Split(q.Get("id"), ",") {
			for _, v := range f.videos {
				if v.ID == id && !f.gone[id] {
					out = append(out, map[string]any{"id": v.ID,
						"snippet": map[string]any{"publishedAt": v.Published.UTC().Format(time.RFC3339), "channelId": "UCchan",
							"title": "Dosa trail " + v.ID, "description": "desc", "channelTitle": "Food Ch",
							"thumbnails": map[string]any{"high": map[string]any{"url": "https://i.ytimg.com/vi/" + v.ID + "/hqdefault.jpg"}}},
						"statistics":     map[string]any{"viewCount": "1200", "likeCount": "30", "commentCount": strconv.Itoa(v.Comments)},
						"contentDetails": map[string]any{"duration": "PT9M5S"}})
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out})
	case "/commentThreads":
		vid := q.Get("videoId")
		if f.disabled[vid] {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"The video identified by the videoId parameter has disabled comments.","errors":[{"reason":"commentsDisabled"}]}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"snippet": map[string]any{
			"videoId": vid, "totalReplyCount": 2,
			"topLevelComment": map[string]any{"id": "c_" + vid, "snippet": map[string]any{
				"videoId": vid, "authorDisplayName": "@viewer", "authorChannelId": map[string]any{"value": "UCviewer"},
				"textOriginal": "Loved the ghee roast", "likeCount": 4, "publishedAt": now0.UTC().Format(time.RFC3339)}}}}}})
	case "/comments":
		var out []any
		for _, id := range strings.Split(q.Get("id"), ",") {
			if f.gone[id] {
				continue
			}
			out = append(out, map[string]any{"id": id, "snippet": map[string]any{"videoId": "v000",
				"authorChannelId": map[string]any{"value": "UCviewer"}, "textOriginal": "hi", "likeCount": 1,
				"publishedAt": now0.UTC().Format(time.RFC3339)}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeYT) requests(path string) []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*http.Request
	for _, r := range f.reqs {
		if path == "" || r.URL.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// videosEvery: n videos newest first, one hour apart, newest 1h before now0.
func videosEvery(n int) []fakeVideo {
	out := make([]fakeVideo, n)
	for i := range out {
		out[i] = fakeVideo{ID: fmt.Sprintf("v%03d", i), Published: now0.Add(-time.Duration(i+1) * time.Hour).Truncate(time.Second)}
	}
	return out
}

type harness struct {
	srv   *httptest.Server
	fake  *fakeYT
	clk   *ratelimit.FakeClock
	store *ratelimit.MemStore
	gate  *ratelimit.Gate
	c     *Client
}

func newHarness(t *testing.T, videos []fakeVideo) *harness {
	t.Helper()
	cfg := config.Default()
	h := &harness{fake: &fakeYT{videos: videos, disabled: map[string]bool{}, gone: map[string]bool{}},
		clk: ratelimit.NewFakeClock(now0), store: ratelimit.NewMemStore()}
	h.srv = httptest.NewServer(h.fake)
	t.Cleanup(h.srv.Close)
	h.gate = ratelimit.NewGate(ratelimit.YouTubeConfig(cfg), ratelimit.GateOptions{Clock: h.clk, Quota: h.store, Breakers: h.store, Rand: func() float64 { return 0 }})
	c, err := New(Options{BaseURL: h.srv.URL, APIKey: testKey, HTTP: h.srv.Client(), Gate: h.gate, Config: cfg.YouTube, Incremental: cfg.Incremental})
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	return h
}

var channel = model.Target{ID: 3, Platform: model.YouTube, Kind: model.KindChannel, Value: "UCchan", Enabled: true}
var query = model.Target{ID: 4, Platform: model.YouTube, Kind: model.KindQuery, Value: "bangalore dosa", Enabled: true}

func assertNoKey(t *testing.T, res model.FetchResult) {
	t.Helper()
	for _, p := range res.Payloads {
		if strings.Contains(p.URL, testKey) || strings.Contains(p.URL, "key=") {
			t.Fatalf("payload url leaks key: %s", p.URL)
		}
	}
	for _, it := range res.Items {
		if strings.Contains(it.SourceURL, testKey) || strings.Contains(it.URL, testKey) {
			t.Fatalf("item url leaks key: %s %s", it.SourceURL, it.URL)
		}
	}
}

func TestChannelPaginatesToWatermark(t *testing.T) {
	vs := videosEvery(120)
	for i := range vs {
		if i%20 == 0 {
			vs[i].Comments = 5
		}
	}
	h := newHarness(t, vs)
	h.fake.disabled["v020"] = true
	wm := vs[70].Published
	cur := model.Cursor{TargetID: 3, WatermarkTS: &wm, WatermarkID: "v070"}
	res, err := h.c.Fetch(context.Background(), channel, cur, connectors.Budget{MaxPages: 5, MaxItems: 500})
	if err != nil {
		t.Fatal(err)
	}
	var videos, comments int
	for _, it := range res.Items {
		switch it.Kind {
		case model.ItemVideo:
			videos++
		case model.ItemComment:
			comments++
			if it.ParentExternalID == "" || it.AuthorHandle != "UCviewer" {
				t.Fatalf("comment %+v", it)
			}
		}
	}
	// v000..v070: v071 is exactly at watermark - 1h.
	if videos != 71 || comments != 3 { // v000, v040, v060 (v020 has comments disabled)
		t.Fatalf("videos=%d comments=%d", videos, comments)
	}
	if res.Pages != 2 || !res.Done {
		t.Fatalf("pages=%d done=%v", res.Pages, res.Done)
	}
	if res.Next.NextPageToken != "" || res.Next.WatermarkID != "v000" || !res.Next.WatermarkTS.Equal(vs[0].Published) {
		t.Fatalf("next %+v", res.Next)
	}
	// channels 1 + playlistItems 2 + videos 2 (50+21) + commentThreads 4.
	if res.Units != 9 || res.Requests != 9 {
		t.Fatalf("units=%d requests=%d", res.Units, res.Requests)
	}
	if used, _ := h.gate.Used(context.Background(), db.MetricUnits); used != 9 {
		t.Fatalf("units recorded %d", used)
	}
	if h.fake.keyErrors != 0 {
		t.Fatal("a request went out without the key")
	}
	assertNoKey(t, res)
	v := res.Items[0]
	if v.ExternalID != "v000" || v.DiscoveredVia != model.ViaYTChannelPlaylist || v.Metrics["views"] != int64(1200) ||
		v.URL != "https://www.youtube.com/watch?v=v000" || len(v.Images) != 1 || v.AuthorHandle != "UCchan" {
		t.Fatalf("video item %+v", v)
	}
	for _, r := range h.fake.requests("/playlistItems") {
		if r.URL.Query().Get("playlistId") != "UUchan" || r.URL.Query().Get("maxResults") != "50" {
			t.Fatalf("playlist params %v", r.URL.Query())
		}
	}
	if got := h.fake.requests("/videos"); len(got) != 2 || len(strings.Split(got[0].URL.Query().Get("id"), ",")) != 50 {
		t.Fatalf("videos.list batching wrong")
	}
	// The uploads playlist is cached: a second fetch skips channels.list.
	if _, err := h.c.Fetch(context.Background(), channel, res.Next, connectors.Budget{MaxPages: 1, MaxItems: 10}); err != nil {
		t.Fatal(err)
	}
	if n := len(h.fake.requests("/channels")); n != 1 {
		t.Fatalf("channels.list called %d times", n)
	}
}

func TestChannelBudgetLeavesSweep(t *testing.T) {
	vs := videosEvery(200)
	h := newHarness(t, vs)
	wm := vs[150].Published
	cur := model.Cursor{TargetID: 3, WatermarkTS: &wm, WatermarkID: "v150"}
	res, err := h.c.Fetch(context.Background(), channel, cur, connectors.Budget{MaxPages: 1, MaxItems: 500})
	if err != nil {
		t.Fatal(err)
	}
	if res.Done || !res.Next.WatermarkTS.Equal(wm) {
		t.Fatalf("done=%v watermark %v", res.Done, res.Next.WatermarkTS)
	}
	sw, ok := connectors.DecodeSweep(res.Next.NextPageToken)
	if !ok || sw.Token != "p50" || sw.HighID != "v000" {
		t.Fatalf("sweep %+v", sw)
	}
	// Resume: continues at p50 and finishes at the watermark.
	res2, err := h.c.Fetch(context.Background(), channel, res.Next, connectors.Budget{MaxPages: 5, MaxItems: 500})
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Done || res2.Next.WatermarkID != "v000" || res2.Items[0].ExternalID != "v050" {
		t.Fatalf("resume done=%v next=%+v first=%s", res2.Done, res2.Next, res2.Items[0].ExternalID)
	}
	if tok := h.fake.requests("/playlistItems")[1].URL.Query().Get("pageToken"); tok != "p50" {
		t.Fatalf("resume token %q", tok)
	}
}

func TestSearchStopsOnLowNewAndCountsSearchCalls(t *testing.T) {
	h := newHarness(t, videosEvery(500))
	allKnown := func(_ context.Context, ids []string) (map[string]bool, error) {
		m := map[string]bool{}
		for _, id := range ids {
			m[id] = true
		}
		return m, nil
	}
	from := now0.Add(-400 * time.Hour)
	res, err := h.c.Fetch(context.Background(), query, model.Cursor{TargetID: 4}, connectors.Budget{MaxPages: 5, MaxItems: 1000, Known: allKnown, DateFrom: &from})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 2 || !res.Done {
		t.Fatalf("pages=%d done=%v", res.Pages, res.Done)
	}
	sr := h.fake.requests("/search")
	if len(sr) != 2 {
		t.Fatalf("search calls %d", len(sr))
	}
	q := sr[0].URL.Query()
	if q.Get("order") != "date" || q.Get("type") != "video" || q.Get("q") != "bangalore dosa" ||
		q.Get("publishedAfter") != from.UTC().Format(time.RFC3339) || q.Get("part") != "snippet" {
		t.Fatalf("search params %v", q)
	}
	if used, _ := h.gate.Used(context.Background(), db.MetricSearchCalls); used != 2 {
		t.Fatalf("search_calls %d", used)
	}
	// search.list does not draw on the unit pool; videos.list does (2 calls).
	if res.Units != 2 {
		t.Fatalf("units %d", res.Units)
	}
	if len(h.fake.requests("/commentThreads")) != 0 {
		t.Fatal("comments fetched for already-known videos")
	}
	for _, it := range res.Items {
		if it.DiscoveredVia != model.ViaYTSearch || it.Query != "bangalore dosa" {
			t.Fatalf("search item %+v", it)
		}
		if strings.Contains(it.SourceURL, "pageToken") || strings.Contains(it.SourceURL, "publishedAfter") {
			t.Fatalf("volatile params in source url %s", it.SourceURL)
		}
	}
	assertNoKey(t, res)
}

func TestSearchDailyCapRefuses(t *testing.T) {
	h := newHarness(t, videosEvery(10))
	h.store.SetQuota(ratelimit.DayOf(now0, ist), "youtube", db.MetricSearchCalls, 100)
	_, err := h.c.Fetch(context.Background(), query, model.Cursor{TargetID: 4}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindQuota || !be.Until.Equal(time.Date(2026, 12, 10, 0, 0, 0, 0, ist)) {
		t.Fatalf("want search cap block, got %v", err)
	}
	if len(h.fake.requests("")) != 0 {
		t.Fatal("search sent past the 100/day cap")
	}
}

func TestUnitsDailyCap(t *testing.T) {
	h := newHarness(t, videosEvery(10))
	h.store.SetQuota(ratelimit.DayOf(now0, ist), "youtube", db.MetricUnits, 9999)
	_, err := h.c.Fetch(context.Background(), channel, model.Cursor{TargetID: 3}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindQuota {
		t.Fatalf("want units cap block, got %v", err)
	}
	if n := len(h.fake.requests("")); n != 1 { // channels.list used the last unit
		t.Fatalf("requests %d", n)
	}
}

func TestRateLimitRetries(t *testing.T) {
	h := newHarness(t, videosEvery(5))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		switch n {
		case 2:
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		case 3:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Rate limit","errors":[{"reason":"rateLimitExceeded"}]}}`))
			return true
		}
		return false
	}
	res, err := h.c.Fetch(context.Background(), channel, model.Cursor{TargetID: 3}, connectors.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) == 0 {
		t.Fatal("no items after retries")
	}
	if h.clk.Slept() < 13*time.Second { // 3s + 10s extra
		t.Fatalf("slept %v", h.clk.Slept())
	}
	if h.gate.Factor() != 0.5 {
		t.Fatalf("factor %v", h.gate.Factor())
	}
}

func TestQuotaExceededBlocksUntilPacificMidnight(t *testing.T) {
	h := newHarness(t, videosEvery(5))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"quota","errors":[{"reason":"quotaExceeded"}]}}`))
		return true
	}
	_, err := h.c.Fetch(context.Background(), channel, model.Cursor{TargetID: 3}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	want := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC) // midnight PST
	if !ok || be.Kind != ratelimit.KindQuota || !be.Until.Equal(want) {
		t.Fatalf("got %v, want quota block until %v", err, want)
	}
	if err := h.gate.Acquire(context.Background()); !errors.Is(err, ratelimit.ErrBlocked) {
		t.Fatalf("gate not held after quotaExceeded: %v", err)
	}
}

func TestServerErrorsOpenBreaker(t *testing.T) {
	h := newHarness(t, videosEvery(5))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":500,"message":"backendError","errors":[{"reason":"backendError"}]}}`))
		return true
	}
	_, err := h.c.Fetch(context.Background(), channel, model.Cursor{TargetID: 3}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindBreaker {
		t.Fatalf("want breaker block, got %v", err)
	}
	if n := len(h.fake.requests("")); n != 3 {
		t.Fatalf("requests %d", n)
	}
}

func TestBadRequestIsPermanentAndRedacted(t *testing.T) {
	h := newHarness(t, videosEvery(5))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid: ` + testKey + `","errors":[{"reason":"keyInvalid"}]}}`))
		return true
	}
	_, err := h.c.Fetch(context.Background(), channel, model.Cursor{TargetID: 3}, connectors.Budget{})
	if !connectors.IsPermanent(err) {
		t.Fatalf("want permanent, got %v", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("error leaks the key: %v", err)
	}
}

func TestNotConfiguredWithoutKey(t *testing.T) {
	g := ratelimit.NewGate(ratelimit.YouTubeConfig(config.Default()), ratelimit.GateOptions{})
	_, err := New(Options{Gate: g})
	if !errors.Is(err, connectors.ErrNotConfigured) {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshVideosAndComments(t *testing.T) {
	h := newHarness(t, videosEvery(60))
	h.fake.gone["v002"] = true
	h.fake.gone["c_gone"] = true
	ids := []string{}
	for i := range 55 {
		ids = append(ids, fmt.Sprintf("v%03d", i))
	}
	res, missing, err := h.c.RefreshVideos(context.Background(), ids, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 54 || len(missing) != 1 || missing[0] != "v002" || res.Units != 2 {
		t.Fatalf("items=%d missing=%v units=%d", len(res.Items), missing, res.Units)
	}
	cres, cmissing, err := h.c.RefreshComments(context.Background(), []string{"c_a", "c_gone"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cres.Items) != 1 || len(cmissing) != 1 || cmissing[0] != "c_gone" || cres.Items[0].ParentExternalID != "v000" {
		t.Fatalf("comments %+v missing %v", cres.Items, cmissing)
	}
	assertNoKey(t, res)
}
