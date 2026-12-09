package arcticshift

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v5"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

var ist = config.Default().Location()

// 10:00 IST, Wednesday 9 Dec 2026.
var now0 = time.Date(2026, 12, 9, 10, 0, 0, 0, ist)

type fakePost struct {
	ID      string
	Created time.Time
	Title   string
}

// fakeArctic serves /api/posts/search (created_utc > after, sort=asc,
// limit) and /api/posts/ids from an in-memory list, and records requests.
type fakeArctic struct {
	mu       sync.Mutex
	posts    []fakePost
	reqs     []*http.Request
	override func(w http.ResponseWriter, r *http.Request, n int) bool // n = request number (1-based)
}

func (f *fakeArctic) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	n := len(f.reqs)
	f.mu.Unlock()
	if f.override != nil && f.override(w, r, n) {
		return
	}
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/posts/search":
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		var out []map[string]any
		for _, p := range f.posts {
			if p.Created.Unix() > after && len(out) < limit {
				out = append(out, postJSON(p, q.Get("subreddit")))
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": out})
	case "/api/posts/ids":
		var out []map[string]any
		for _, id := range strings.Split(q.Get("ids"), ",") {
			for _, p := range f.posts {
				if p.ID == id {
					out = append(out, postJSON(p, "bangalore"))
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": out})
	default:
		http.NotFound(w, r)
	}
}

func postJSON(p fakePost, sub string) map[string]any {
	title := p.Title
	if title == "" {
		title = "post " + p.ID
	}
	return map[string]any{
		"id": p.ID, "author": "user_" + p.ID, "created_utc": p.Created.Unix(), "subreddit": sub,
		"title": title, "selftext": "body", "score": 10, "num_comments": 3,
		"url": "https://www.reddit.com/r/" + sub + "/comments/" + p.ID + "/", "link_flair_text": nil,
		"over_18": false, "retrieved_on": p.Created.Add(time.Hour).Unix(),
	}
}

func (f *fakeArctic) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.reqs...)
}

// postsEvery returns n posts spaced `every` apart, the newest `newestAgo`
// before now0, oldest first.
func postsEvery(n int, every, newestAgo time.Duration) []fakePost {
	out := make([]fakePost, n)
	for i := range out {
		out[i] = fakePost{ID: fmt.Sprintf("p%03d", i), Created: now0.Add(-newestAgo - time.Duration(n-1-i)*every).Truncate(time.Second)}
	}
	return out
}

type harness struct {
	srv   *httptest.Server
	fake  *fakeArctic
	clk   *ratelimit.FakeClock
	store *ratelimit.MemStore
	gate  *ratelimit.Gate
	c     *Client
	cfg   config.Config
}

func newHarness(t *testing.T, posts []fakePost) *harness {
	t.Helper()
	h := &harness{fake: &fakeArctic{posts: posts}, clk: ratelimit.NewFakeClock(now0), store: ratelimit.NewMemStore(), cfg: config.Default()}
	h.srv = httptest.NewServer(h.fake)
	t.Cleanup(h.srv.Close)
	gc := ratelimit.ArcticShiftConfig(h.cfg)
	steps := []time.Duration{30 * time.Second, 2 * time.Minute, 8 * time.Minute}
	gc.NewBackOff = func() backoff.BackOff { return &ratelimit.StepBackOff{Steps: steps} }
	h.gate = ratelimit.NewGate(gc, ratelimit.GateOptions{Clock: h.clk, Quota: h.store, Breakers: h.store, Rand: func() float64 { return 0 }})
	c, err := New(Options{BaseURL: h.srv.URL, HTTP: h.srv.Client(), ContactEmail: "ops@example.com", Gate: h.gate,
		Config: h.cfg.ArcticShift, Overlap: time.Hour, InitialLookback: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	return h
}

var target = model.Target{ID: 7, Platform: model.Reddit, Kind: model.KindSubreddit, Value: "r/bangalore", Enabled: true}

func ids(items []model.FetchedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ExternalID
	}
	return out
}

func TestFetchPaginatesAscendingWithoutGaps(t *testing.T) {
	posts := postsEvery(250, time.Minute, time.Hour) // all within the 7-day lookback
	h := newHarness(t, posts)
	res, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 5, MaxItems: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 250 || res.Pages != 3 || !res.Done || res.Requests != 3 || len(res.Payloads) != 3 {
		t.Fatalf("items=%d pages=%d done=%v requests=%d payloads=%d", len(res.Items), res.Pages, res.Done, res.Requests, len(res.Payloads))
	}
	seen := map[string]bool{}
	for _, it := range res.Items {
		if seen[it.ExternalID] {
			t.Fatalf("duplicate %s", it.ExternalID)
		}
		seen[it.ExternalID] = true
	}
	last := posts[249]
	if res.Next.WatermarkTS == nil || !res.Next.WatermarkTS.Equal(last.Created) || res.Next.WatermarkID != "t3_"+last.ID {
		t.Fatalf("watermark %v %s", res.Next.WatermarkTS, res.Next.WatermarkID)
	}
	for i, r := range h.fake.requests() {
		q := r.URL.Query()
		if q.Get("fields") != PostFields || q.Get("limit") != "100" || q.Get("sort") != "asc" || q.Get("subreddit") != "bangalore" {
			t.Fatalf("request %d params %v", i, q)
		}
		if ua := r.Header.Get("User-Agent"); ua != "bengaluru-food-pulse/0.1 (+mailto:ops@example.com)" {
			t.Fatalf("UA %q", ua)
		}
	}
	// Page 2 starts one second before the newest post of page 1.
	q2 := h.fake.requests()[1].URL.Query()
	if q2.Get("after") != strconv.FormatInt(posts[99].Created.Unix()-1, 10) {
		t.Fatalf("page 2 after=%s", q2.Get("after"))
	}
	// Mapping.
	it := res.Items[0]
	if it.Kind != model.ItemPost || it.DiscoveredVia != model.ViaRedditListing || it.Query != "bangalore" ||
		it.URL != "https://www.reddit.com/r/bangalore/comments/p000/" || it.AuthorHandle != "user_p000" {
		t.Fatalf("mapped item %+v", it)
	}
	if it.SourceURL != h.srv.URL+"/api/posts/search?subreddit=bangalore" {
		t.Fatalf("source url %s", it.SourceURL)
	}
	if len(it.Links) != 0 {
		t.Fatalf("reddit self link kept as a link: %v", it.Links)
	}
	if _, ok := it.Metrics["final_at"]; ok {
		t.Fatal("fresh post marked final")
	}
}

func TestFetchStartsAtWatermarkMinusOverlap(t *testing.T) {
	posts := postsEvery(100, 10*time.Minute, time.Hour)
	h := newHarness(t, posts)
	wm := posts[80].Created
	cur := model.Cursor{TargetID: 7, WatermarkTS: &wm, WatermarkID: "t3_p080"}
	res, err := h.c.Fetch(context.Background(), target, cur, connectors.Budget{MaxPages: 5, MaxItems: 1000})
	if err != nil {
		t.Fatal(err)
	}
	after := h.fake.requests()[0].URL.Query().Get("after")
	if after != strconv.FormatInt(wm.Add(-time.Hour).Unix(), 10) {
		t.Fatalf("after=%s want watermark-1h", after)
	}
	// Posts 75..99 are newer than watermark-1h (post 74 is exactly at it).
	if len(res.Items) != 25 || res.Items[0].ExternalID != "t3_p075" || !res.Done || res.Requests != 1 {
		t.Fatalf("items %v done=%v", ids(res.Items), res.Done)
	}
	if !res.Next.WatermarkTS.Equal(posts[99].Created) {
		t.Fatalf("watermark %v", res.Next.WatermarkTS)
	}
}

func TestFetchBudgetStopKeepsNoGap(t *testing.T) {
	posts := postsEvery(250, time.Minute, time.Hour)
	h := newHarness(t, posts)
	res, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 1, MaxItems: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 100 || res.Done {
		t.Fatalf("items=%d done=%v", len(res.Items), res.Done)
	}
	if !res.Next.WatermarkTS.Equal(posts[99].Created) {
		t.Fatalf("watermark %v want newest kept", res.Next.WatermarkTS)
	}
	// The next run continues from there (minus overlap) and reaches the end.
	res2, err := h.c.Fetch(context.Background(), target, res.Next, connectors.Budget{MaxPages: 5, MaxItems: 1000})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, it := range append(res.Items, res2.Items...) {
		got[it.ExternalID] = true
	}
	if len(got) != 250 {
		t.Fatalf("two runs covered %d of 250 posts", len(got))
	}

	// MaxItems cuts inside a page: the watermark is the newest post kept.
	h2 := newHarness(t, posts)
	res3, err := h2.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 5, MaxItems: 30})
	if err != nil {
		t.Fatal(err)
	}
	if len(res3.Items) != 30 || !res3.Next.WatermarkTS.Equal(posts[29].Created) {
		t.Fatalf("items=%d wm=%v", len(res3.Items), res3.Next.WatermarkTS)
	}
}

func TestFetchDateFromAboveWatermarkKeepsWatermark(t *testing.T) {
	posts := postsEvery(50, time.Hour, time.Hour)
	h := newHarness(t, posts)
	wm := posts[0].Created.Add(-24 * time.Hour)
	from := posts[40].Created
	cur := model.Cursor{TargetID: 7, WatermarkTS: &wm, WatermarkID: "t3_old"}
	res, err := h.c.Fetch(context.Background(), target, cur, connectors.Budget{MaxPages: 5, MaxItems: 1000, DateFrom: &from})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 9 {
		t.Fatalf("items %d", len(res.Items))
	}
	if !res.Next.WatermarkTS.Equal(wm) || res.Next.WatermarkID != "t3_old" {
		t.Fatalf("watermark moved over a gap: %v", res.Next.WatermarkTS)
	}
}

func TestFetch429HoldsAndHalvesRate(t *testing.T) {
	h := newHarness(t, postsEvery(10, time.Minute, time.Hour))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		if n == 1 {
			w.Header().Set("X-RateLimit-Reset", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		return false
	}
	res, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 5, MaxItems: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 10 || res.Requests != 2 {
		t.Fatalf("items=%d requests=%d", len(res.Items), res.Requests)
	}
	if h.clk.Slept() < 15*time.Second { // reset 5s + at least 10s
		t.Fatalf("slept %v after 429", h.clk.Slept())
	}
	if h.gate.Factor() != 0.5 {
		t.Fatalf("rate factor %v, want halved", h.gate.Factor())
	}
	if used, _ := h.gate.Used(context.Background(), db.MetricRequests); used != 2 {
		t.Fatalf("requests counted %d", used)
	}
}

func TestFetch429LongResetSnoozes(t *testing.T) {
	h := newHarness(t, postsEvery(10, time.Minute, time.Hour))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.Header().Set("X-RateLimit-Reset", "900")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}
	cur := model.Cursor{TargetID: 7}
	res, err := h.c.Fetch(context.Background(), target, cur, connectors.Budget{MaxPages: 5, MaxItems: 100})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindRate || be.Until.Before(now0.Add(910*time.Second)) {
		t.Fatalf("want rate block past reset, got %v", err)
	}
	if len(h.fake.requests()) != 1 || res.Next.WatermarkTS != nil {
		t.Fatalf("requests=%d next=%+v", len(h.fake.requests()), res.Next)
	}
}

func TestFetchBreakerOpensAfterThreeFailures(t *testing.T) {
	h := newHarness(t, postsEvery(10, time.Minute, time.Hour))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("upstream down"))
		return true
	}
	_, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 5, MaxItems: 100})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindBreaker {
		t.Fatalf("want breaker block, got %v", err)
	}
	if n := len(h.fake.requests()); n != 3 {
		t.Fatalf("requests %d, want 3", n)
	}
	// Backoff 30s then 2m between the three attempts.
	if s := h.clk.Slept(); s < 30*time.Second+2*time.Minute {
		t.Fatalf("slept %v", s)
	}
	b, _ := h.store.LoadBreaker(context.Background(), "reddit")
	if b.State != db.BreakerOpen || b.PausedUntil == nil || !b.PausedUntil.Equal(be.Until) {
		t.Fatalf("breaker %+v", b)
	}
	if !be.Until.Equal(h.clk.Now().Add(30 * time.Minute)) {
		t.Fatalf("pause until %v", be.Until)
	}
	// While open, no request is sent.
	_, err = h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{})
	if !errors.Is(err, ratelimit.ErrBlocked) || len(h.fake.requests()) != 3 {
		t.Fatalf("open breaker let a request through: %v", err)
	}
}

func TestFetch403RetriedAnd400Permanent(t *testing.T) {
	h := newHarness(t, postsEvery(5, time.Minute, time.Hour))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		if n == 1 {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		return false
	}
	res, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{})
	if err != nil || len(res.Items) != 5 {
		t.Fatalf("403 then 200: items=%d err=%v", len(res.Items), err)
	}
	if b, _ := h.gate.Breaker(context.Background()); b.ConsecutiveFailures != 0 {
		t.Fatalf("success did not reset failures: %+v", b)
	}

	h2 := newHarness(t, nil)
	h2.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad subreddit"}`))
		return true
	}
	_, err = h2.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{})
	if !connectors.IsPermanent(err) || len(h2.fake.requests()) != 1 {
		t.Fatalf("400 should be permanent without retry: %v", err)
	}
}

func TestFetchDailyCap(t *testing.T) {
	h := newHarness(t, postsEvery(250, time.Minute, time.Hour))
	h.store.SetQuota(ratelimit.DayOf(now0, ist), "reddit", db.MetricRequests, int64(h.cfg.ArcticShift.DailyCap-1))
	_, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 5, MaxItems: 1000})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindQuota {
		t.Fatalf("want quota block, got %v", err)
	}
	if want := time.Date(2026, 12, 10, 0, 0, 0, 0, ist); !be.Until.Equal(want) {
		t.Fatalf("until %v want next IST midnight", be.Until)
	}
	if n := len(h.fake.requests()); n != 1 {
		t.Fatalf("requests %d; the 2,001st must not be sent", n)
	}
}

func TestFetchTimeoutHalvesLimit(t *testing.T) {
	h := newHarness(t, postsEvery(40, time.Minute, time.Hour))
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		switch {
		case limit > 50:
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte("Query timed out"))
			return true
		case limit > 25:
			_, _ = w.Write([]byte(`{"data":null,"error":"Query timed out. Try a smaller limit."}`))
			return true
		}
		return false
	}
	res, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{MaxPages: 5, MaxItems: 1000})
	if err != nil {
		t.Fatal(err)
	}
	var limits []string
	for _, r := range h.fake.requests() {
		limits = append(limits, r.URL.Query().Get("limit"))
	}
	if strings.Join(limits[:3], ",") != "100,50,25" {
		t.Fatalf("limits %v", limits)
	}
	if len(res.Items) != 40 || !res.Done {
		t.Fatalf("items=%d done=%v limits=%v", len(res.Items), res.Done, limits)
	}
	if b, _ := h.gate.Breaker(context.Background()); b.ConsecutiveFailures != 0 {
		t.Fatalf("timeouts that were halved should not count as failures: %+v", b)
	}
}

func TestCommentTree(t *testing.T) {
	body, err := os.ReadFile("testdata/comment_tree.json")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, nil)
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		if r.URL.Path == "/api/comments/tree" {
			_, _ = w.Write(body)
			return true
		}
		return false
	}
	res, err := h.c.CommentTree(context.Background(), "p1", "Bangalore", nil)
	if err != nil {
		t.Fatal(err)
	}
	q := h.fake.requests()[0].URL.Query()
	if q.Get("link_id") != "t3_p1" || q.Get("limit") != strconv.Itoa(TreeLimit) {
		t.Fatalf("tree params %v", q)
	}
	if got := strings.Join(ids(res.Items), ","); got != "t1_c1,t1_c2,t1_c3,t1_c4" {
		t.Fatalf("comments %s", got)
	}
	depth := map[string]any{}
	for _, it := range res.Items {
		if it.Kind != model.ItemComment || it.ParentExternalID != "t3_p1" || it.DiscoveredVia != model.ViaRedditCommentTree {
			t.Fatalf("comment mapping %+v", it)
		}
		if it.SourceURL != h.srv.URL+"/api/comments/tree?link_id=t3_p1" || it.Query != "bangalore" {
			t.Fatalf("source %s query %s", it.SourceURL, it.Query)
		}
		depth[it.ExternalID] = it.Metrics["depth"]
	}
	if depth["t1_c1"] != 0 || depth["t1_c2"] != 1 || depth["t1_c4"] != 1 {
		t.Fatalf("depths %v", depth)
	}
	if res.Items[1].Metrics["parent_id"] != "t1_c1" || res.Items[1].PublishedAt == nil {
		t.Fatalf("reply metrics %+v", res.Items[1])
	}
	if res.Requests != 1 || len(res.Payloads) != 1 {
		t.Fatalf("requests %d payloads %d", res.Requests, len(res.Payloads))
	}
}

func TestPostsByIDsBatchesAndMarksFinal(t *testing.T) {
	posts := postsEvery(150, time.Minute, 50*time.Hour)
	h := newHarness(t, posts)
	var full []string
	for _, p := range posts {
		full = append(full, "t3_"+p.ID)
	}
	res, err := h.c.PostsByIDs(context.Background(), full, nil)
	if err != nil {
		t.Fatal(err)
	}
	reqs := h.fake.requests()
	if len(reqs) != 2 || res.Requests != 2 || len(res.Items) != 150 {
		t.Fatalf("requests=%d items=%d", len(reqs), len(res.Items))
	}
	first := strings.Split(reqs[0].URL.Query().Get("ids"), ",")
	if len(first) != 100 || first[0] != "p000" || reqs[0].URL.Query().Get("fields") != PostFields {
		t.Fatalf("ids batch %v", first[:3])
	}
	for _, it := range res.Items {
		if _, ok := it.Metrics["final_at"]; !ok {
			t.Fatalf("not final: %s", it.ExternalID)
		}
	}
}

func TestOldPostsAreFinalOnFirstFetch(t *testing.T) {
	posts := postsEvery(3, time.Minute, 72*time.Hour)
	h := newHarness(t, posts)
	from := now0.Add(-100 * time.Hour)
	res, err := h.c.Fetch(context.Background(), target, model.Cursor{TargetID: 7}, connectors.Budget{DateFrom: &from})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range res.Items {
		if _, ok := it.Metrics["final_at"]; !ok {
			t.Fatalf("post older than 48h not marked final: %s", it.ExternalID)
		}
	}
}

func TestNewRefusesRedditBaseURL(t *testing.T) {
	g := ratelimit.NewGate(ratelimit.ArcticShiftConfig(config.Default()), ratelimit.GateOptions{})
	for _, base := range []string{"https://www.reddit.com", "https://old.reddit.com/", "https://api.redd.it"} {
		if _, err := New(Options{BaseURL: base, Gate: g}); !errors.Is(err, connectors.ErrForbiddenHost) {
			t.Fatalf("New(%s) err=%v", base, err)
		}
	}
	if _, err := New(Options{BaseURL: "https://arctic-shift.photon-reddit.com", Gate: g}); err != nil {
		t.Fatalf("arctic shift base refused: %v", err)
	}
}

func TestIsFoodRelated(t *testing.T) {
	cases := []struct {
		sub, flair, title, body string
		want                    bool
	}{
		{"bangalore", "", "Best biryani near Koramangala?", "", true},
		{"bangalorefoodies", "", "Weekend plans", "", true},
		{"bangalore", "Food", "Help", "", true},
		{"bangalore", "", "Traffic on ORR again", "Silk board is a mess", false},
		{"hyderabad", "", "Looking for a flat", "Near a good cafe would be nice", true},
		{"chennai", "", "Metro update", "barricades near the station", false},
		{"bangalore", "", "Where to eat after 11pm", "", true},
	}
	for _, c := range cases {
		if got := IsFoodRelated(c.sub, c.flair, c.title, c.body); got != c.want {
			t.Errorf("IsFoodRelated(%q,%q,%q) = %v", c.sub, c.flair, c.title, got)
		}
	}
}

func TestNormalizeSubreddit(t *testing.T) {
	for in, want := range map[string]string{"r/bangalore": "bangalore", "/r/Bangalore/": "Bangalore", " india ": "india"} {
		if got := NormalizeSubreddit(in); got != want {
			t.Errorf("%q -> %q", in, got)
		}
	}
}
