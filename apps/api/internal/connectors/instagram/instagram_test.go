package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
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

const (
	testToken   = "EAATESTTOKEN0123456789"
	testAccount = "17841400000000000"
)

var ist = config.Default().Location()

// 10:00 IST Wednesday 9 Dec 2026.
var now0 = time.Date(2026, 12, 9, 10, 0, 0, 0, ist)

type fakeMedia struct {
	ID string
	At time.Time
}

var (
	afterRe = regexp.MustCompile(`media\.after\(([^)]*)\)`)
	limitRe = regexp.MustCompile(`limit\((\d+)\)`)
	userRe  = regexp.MustCompile(`business_discovery\.username\(([^)]*)\)`)
)

type fakeGraph struct {
	mu       sync.Mutex
	media    []fakeMedia // newest first
	reqs     []*http.Request
	override func(w http.ResponseWriter, r *http.Request, n int) bool
}

func (f *fakeGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	n := len(f.reqs)
	f.mu.Unlock()
	if f.override != nil && f.override(w, r, n) {
		return
	}
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	paged := func(start, size int) ([]any, string) {
		end := min(len(f.media), start+size)
		var out []any
		for _, m := range f.media[start:end] {
			out = append(out, map[string]any{"id": m.ID, "caption": "Filter coffee at " + m.ID, "comments_count": 2,
				"like_count": 40, "media_type": "IMAGE", "media_product_type": "FEED",
				"media_url": "https://scontent.cdninstagram.com/" + m.ID + ".jpg",
				"permalink": "https://www.instagram.com/p/" + m.ID + "/", "timestamp": m.At.UTC().Format("2006-01-02T15:04:05-0700"),
				"username": "blrfoodie"})
		}
		return out, fmt.Sprintf("c%d", end)
	}
	switch {
	case r.URL.Path == "/v27.0/"+testAccount:
		fields := q.Get("fields")
		start := 0
		if m := afterRe.FindStringSubmatch(fields); m != nil {
			start, _ = strconv.Atoi(strings.TrimPrefix(m[1], "c"))
		}
		size := 25
		if m := limitRe.FindStringSubmatch(fields); m != nil {
			size, _ = strconv.Atoi(m[1])
		}
		user := userRe.FindStringSubmatch(fields)[1]
		data, after := paged(start, size)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": testAccount, "business_discovery": map[string]any{
			"username": user, "id": "1789", "media": map[string]any{"data": data,
				"paging": map[string]any{"cursors": map[string]any{"before": "c0", "after": after}}}}})
	case r.URL.Path == "/v27.0/ig_hashtag_search":
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "1784hash"}}})
	case r.URL.Path == "/v27.0/1784hash/recent_media":
		start, _ := strconv.Atoi(strings.TrimPrefix(q.Get("after"), "c"))
		size, _ := strconv.Atoi(q.Get("limit"))
		data, after := paged(start, size)
		paging := map[string]any{"cursors": map[string]any{"after": after}}
		if start+size < len(f.media) {
			paging["next"] = "https://graph.facebook.com/v27.0/1784hash/recent_media?after=" + after
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "paging": paging})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeGraph) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.reqs...)
}

func mediaEvery(n int, every time.Duration) []fakeMedia {
	out := make([]fakeMedia, n)
	for i := range out {
		out[i] = fakeMedia{ID: fmt.Sprintf("m%03d", i), At: now0.Add(-time.Duration(i+1) * every).Truncate(time.Second)}
	}
	return out
}

type harness struct {
	srv   *httptest.Server
	fake  *fakeGraph
	clk   *ratelimit.FakeClock
	store *ratelimit.MemStore
	gate  *ratelimit.Gate
	c     *Client
}

func newHarness(t *testing.T, media []fakeMedia, hashtags bool) *harness {
	t.Helper()
	cfg := config.Default()
	cfg.Instagram.HashtagsEnabled = hashtags
	h := &harness{fake: &fakeGraph{media: media}, clk: ratelimit.NewFakeClock(now0), store: ratelimit.NewMemStore()}
	h.srv = httptest.NewServer(h.fake)
	t.Cleanup(h.srv.Close)
	h.gate = ratelimit.NewGate(ratelimit.InstagramConfig(cfg), ratelimit.GateOptions{Clock: h.clk, Quota: h.store, Breakers: h.store, Rand: func() float64 { return 0 }})
	c, err := New(Options{BaseURL: h.srv.URL, AccountID: testAccount, Token: testToken, HTTP: h.srv.Client(), Gate: h.gate,
		Config: cfg.Instagram, Incremental: cfg.Incremental})
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	return h
}

var account = model.Target{ID: 9, Platform: model.Instagram, Kind: model.KindIGAccount, Value: "@blrfoodie", Enabled: true}
var hashtag = model.Target{ID: 10, Platform: model.Instagram, Kind: model.KindHashtag, Value: "#bangalorefood", Enabled: true}

func assertNoToken(t *testing.T, res model.FetchResult) {
	t.Helper()
	for _, p := range res.Payloads {
		if strings.Contains(p.URL, testToken) || strings.Contains(p.URL, "access_token") {
			t.Fatalf("payload url leaks token: %s", p.URL)
		}
	}
	for _, it := range res.Items {
		if strings.Contains(it.SourceURL, testToken) || strings.Contains(it.SourceURL, "access_token") {
			t.Fatalf("source url leaks token: %s", it.SourceURL)
		}
	}
}

func TestAccountPaginatesToWatermark(t *testing.T) {
	ms := mediaEvery(80, 2*time.Hour)
	h := newHarness(t, ms, false)
	wm := ms[30].At
	cur := model.Cursor{TargetID: 9, WatermarkTS: &wm, WatermarkID: "m030"}
	res, err := h.c.Fetch(context.Background(), account, cur, connectors.Budget{MaxPages: 5, MaxItems: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 31 || res.Pages != 2 || !res.Done {
		t.Fatalf("items=%d pages=%d done=%v", len(res.Items), res.Pages, res.Done)
	}
	if res.Next.WatermarkID != "m000" || !res.Next.WatermarkTS.Equal(ms[0].At) || res.Next.NextPageToken != "" {
		t.Fatalf("next %+v", res.Next)
	}
	reqs := h.fake.requests()
	f2 := reqs[1].URL.Query().Get("fields")
	if !strings.Contains(f2, "business_discovery.username(blrfoodie)") || !strings.Contains(f2, "media.after(c25).limit(25)") ||
		!strings.Contains(f2, MediaFields) {
		t.Fatalf("page 2 fields %s", f2)
	}
	for _, r := range reqs {
		if r.URL.Query().Get("access_token") != testToken {
			t.Fatal("request without token")
		}
	}
	assertNoToken(t, res)
	it := res.Items[0]
	if it.Kind != model.ItemPost || it.DiscoveredVia != model.ViaIGAccount || it.Query != "blrfoodie" ||
		it.URL != "https://www.instagram.com/p/m000/" || it.Metrics["likes"] != int64(40) || len(it.Images) != 1 ||
		it.PublishedAt == nil || !it.PublishedAt.Equal(ms[0].At) {
		t.Fatalf("item %+v", it)
	}
	// Hourly and daily call counters.
	if used, _ := h.gate.Used(context.Background(), db.HourMetric(10)); used != 2 {
		t.Fatalf("calls_h10 %d", used)
	}
	if used, _ := h.gate.Used(context.Background(), db.MetricRequests); used != 2 {
		t.Fatalf("requests %d", used)
	}
	// 200/hour bucket: the second call waits 18s.
	if h.clk.Slept() < 18*time.Second {
		t.Fatalf("slept %v", h.clk.Slept())
	}
}

func TestAccountBudgetLeavesSweep(t *testing.T) {
	ms := mediaEvery(100, time.Hour)
	h := newHarness(t, ms, false)
	res, err := h.c.Fetch(context.Background(), account, model.Cursor{TargetID: 9}, connectors.Budget{MaxPages: 1, MaxItems: 500})
	if err != nil {
		t.Fatal(err)
	}
	sw, ok := connectors.DecodeSweep(res.Next.NextPageToken)
	if !ok || sw.Token != "c25" || res.Next.WatermarkTS != nil || res.Done {
		t.Fatalf("next %+v sweep %+v", res.Next, sw)
	}
}

func TestThrottleWithRegainHeaderRetries(t *testing.T) {
	h := newHarness(t, mediaEvery(5, time.Hour), false)
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		if n == 1 {
			w.Header().Set("X-Business-Use-Case-Usage", `{"1789":[{"type":"instagram","call_count":100,"estimated_time_to_regain_access":1}]}`)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Application request limit reached","type":"OAuthException","code":4}}`))
			return true
		}
		return false
	}
	res, err := h.c.Fetch(context.Background(), account, model.Cursor{TargetID: 9}, connectors.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 5 || res.Requests != 2 {
		t.Fatalf("items=%d requests=%d", len(res.Items), res.Requests)
	}
	if h.clk.Slept() < 70*time.Second || h.gate.Factor() != 0.5 {
		t.Fatalf("slept %v factor %v", h.clk.Slept(), h.gate.Factor())
	}
}

func Test429WithoutHeadersSnoozesToNextHour(t *testing.T) {
	h := newHarness(t, mediaEvery(5, time.Hour), false)
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}
	_, err := h.c.Fetch(context.Background(), account, model.Cursor{TargetID: 9}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindRate || be.Until.Before(time.Date(2026, 12, 9, 11, 0, 0, 0, ist)) {
		t.Fatalf("got %v", err)
	}
}

func TestServerErrorsOpenBreaker(t *testing.T) {
	h := newHarness(t, mediaEvery(5, time.Hour), false)
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"An unknown error occurred","type":"OAuthException","code":1}}`))
		return true
	}
	_, err := h.c.Fetch(context.Background(), account, model.Cursor{TargetID: 9}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindBreaker || len(h.fake.requests()) != 3 {
		t.Fatalf("got %v after %d requests", err, len(h.fake.requests()))
	}
}

func TestHourlyCapRefuses(t *testing.T) {
	h := newHarness(t, mediaEvery(5, time.Hour), false)
	h.store.SetQuota(ratelimit.DayOf(now0, ist), "instagram", db.HourMetric(10), 200)
	_, err := h.c.Fetch(context.Background(), account, model.Cursor{TargetID: 9}, connectors.Budget{})
	be, ok := ratelimit.AsBlocked(err)
	if !ok || be.Kind != ratelimit.KindQuota || !be.Until.Equal(time.Date(2026, 12, 9, 11, 0, 0, 0, ist)) {
		t.Fatalf("got %v", err)
	}
	if len(h.fake.requests()) != 0 {
		t.Fatal("request sent past the hourly cap")
	}
}

func TestPermanentErrorRedactsToken(t *testing.T) {
	h := newHarness(t, nil, false)
	h.fake.override = func(w http.ResponseWriter, r *http.Request, n int) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid OAuth access token ` + testToken + `","type":"OAuthException","code":190}}`))
		return true
	}
	_, err := h.c.Fetch(context.Background(), account, model.Cursor{TargetID: 9}, connectors.Budget{})
	if !connectors.IsPermanent(err) || strings.Contains(err.Error(), testToken) {
		t.Fatalf("got %v", err)
	}
}

func TestHashtagDisabledByDefault(t *testing.T) {
	h := newHarness(t, mediaEvery(5, time.Hour), false)
	_, err := h.c.Fetch(context.Background(), hashtag, model.Cursor{TargetID: 10}, connectors.Budget{})
	var skip *connectors.SkipError
	if !errors.As(err, &skip) || len(h.fake.requests()) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestHashtagWhenEnabled(t *testing.T) {
	h := newHarness(t, mediaEvery(120, 10*time.Minute), true)
	res, err := h.c.Fetch(context.Background(), hashtag, model.Cursor{TargetID: 10}, connectors.Budget{MaxPages: 2, MaxItems: 500})
	if err != nil {
		t.Fatal(err)
	}
	reqs := h.fake.requests()
	if reqs[0].URL.Path != "/v27.0/ig_hashtag_search" || reqs[0].URL.Query().Get("q") != "bangalorefood" {
		t.Fatalf("first request %s", reqs[0].URL)
	}
	if len(res.Items) != 100 || res.Pages != 2 || reqs[2].URL.Query().Get("after") != "c50" {
		t.Fatalf("items=%d pages=%d", len(res.Items), res.Pages)
	}
	if res.Items[0].DiscoveredVia != model.ViaIGHashtag || res.Items[0].Query != "bangalorefood" {
		t.Fatalf("item %+v", res.Items[0])
	}
	assertNoToken(t, res)
}

func TestNotConfigured(t *testing.T) {
	g := ratelimit.NewGate(ratelimit.InstagramConfig(config.Default()), ratelimit.GateOptions{})
	if _, err := New(Options{Gate: g, Token: "x"}); !errors.Is(err, connectors.ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
}
