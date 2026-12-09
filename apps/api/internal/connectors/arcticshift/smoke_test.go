package arcticshift

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

// smokeTransport allows at most max requests, only to the Arctic Shift host,
// and logs status and rate-limit headers.
type smokeTransport struct {
	t    *testing.T
	max  int64
	n    atomic.Int64
	base http.RoundTripper
}

func (s *smokeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() != "arctic-shift.photon-reddit.com" {
		return nil, fmt.Errorf("smoke: refusing host %s", r.URL.Hostname())
	}
	if n := s.n.Add(1); n > s.max {
		return nil, errors.New("smoke: request budget of 3 used up")
	}
	resp, err := s.base.RoundTrip(r)
	if err != nil {
		s.t.Logf("request %d %s -> error %v", s.n.Load(), r.URL.Path, err)
		return nil, err
	}
	s.t.Logf("request %d GET %s?%s -> HTTP %d, UA %q, X-RateLimit-Remaining=%q X-RateLimit-Reset=%q, Content-Type=%q",
		s.n.Load(), r.URL.Path, r.URL.RawQuery, resp.StatusCode, r.Header.Get("User-Agent"),
		resp.Header.Get("X-RateLimit-Remaining"), resp.Header.Get("X-RateLimit-Reset"), resp.Header.Get("Content-Type"))
	return resp, nil
}

// TestSmokeArcticShift is the only test that touches the network. It runs
// with SMOKE=1 and sends at most 3 requests to Arctic Shift (never Reddit):
// one posts page for r/bangalore, one comment tree, one comments page.
func TestSmokeArcticShift(t *testing.T) {
	if os.Getenv("SMOKE") != "1" {
		t.Skip("set SMOKE=1 to run the Arctic Shift smoke test (3 real requests)")
	}
	cfg := config.Default()
	cfg.ArcticShift.PageLimit = 5
	st := &smokeTransport{t: t, max: 3, base: http.DefaultTransport}
	hc := connectors.NewHTTPClient(60*time.Second, os.Getenv("CONTACT_EMAIL"), st)
	gate := ratelimit.NewGate(ratelimit.ArcticShiftConfig(cfg), ratelimit.GateOptions{})
	c, err := New(Options{BaseURL: cfg.ArcticShift.BaseURL, HTTP: hc, ContactEmail: os.Getenv("CONTACT_EMAIL"), Gate: gate,
		Config: cfg.ArcticShift, Overlap: time.Hour, InitialLookback: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	target := model.Target{ID: 1, Platform: model.Reddit, Kind: model.KindSubreddit, Value: "bangalore"}

	res, err := c.Fetch(ctx, target, model.Cursor{TargetID: 1}, connectors.Budget{MaxPages: 1, MaxItems: 5})
	if err != nil {
		t.Fatalf("posts search: %v", err)
	}
	t.Logf("posts: %d items, pages %d, requests %d, done %v, next watermark %v (%s)",
		len(res.Items), res.Pages, res.Requests, res.Done, res.Next.WatermarkTS, res.Next.WatermarkID)
	if len(res.Payloads) > 0 {
		t.Logf("posts envelope (first 240 bytes): %s", head(res.Payloads[0].Body, 240))
		t.Logf("posts snapshot url: %s", res.Payloads[0].URL)
	}
	for _, it := range res.Items {
		t.Logf("  post %s created %s score=%v comments=%v final=%v food=%v title=%q", it.ExternalID,
			it.PublishedAt.UTC().Format(time.RFC3339), it.Metrics["score"], it.Metrics["num_comments"],
			it.Metrics["final_at"] != nil, IsFoodRelated(it.Query, fmt.Sprint(it.Metrics["flair"]), it.Title, it.Body), head([]byte(it.Title), 60))
	}
	if len(res.Items) == 0 {
		t.Fatal("no posts returned for r/bangalore in the last 24h")
	}

	// Comment tree of the post with the most comments.
	nc := func(it model.FetchedItem) int64 { n, _ := it.Metrics["num_comments"].(int64); return n }
	best := res.Items[0]
	for _, it := range res.Items {
		if nc(it) > nc(best) {
			best = it
		}
	}
	tree, err := c.CommentTree(ctx, best.ExternalID, "bangalore", nil)
	if err != nil {
		t.Fatalf("comment tree: %v", err)
	}
	t.Logf("comment tree for %s (num_comments=%v): %d comments, requests %d", best.ExternalID, best.Metrics["num_comments"], len(tree.Items), tree.Requests)
	if len(tree.Payloads) > 0 {
		t.Logf("tree envelope (first 400 bytes): %s", head(tree.Payloads[0].Body, 400))
	}
	for i, it := range tree.Items {
		if i == 3 {
			break
		}
		t.Logf("  comment %s parent=%s depth=%v reply_to=%v", it.ExternalID, it.ParentExternalID, it.Metrics["depth"], it.Metrics["parent_id"])
	}

	cm, err := c.SearchComments(ctx, "bangalore", time.Now().Add(-6*time.Hour), nil)
	if err != nil {
		t.Fatalf("comments search: %v", err)
	}
	t.Logf("comments search: %d comments, done %v", len(cm.Items), cm.Done)
	if len(cm.Payloads) > 0 {
		t.Logf("comments envelope (first 240 bytes): %s", head(cm.Payloads[0].Body, 240))
	}
	if n := st.n.Load(); n > 3 {
		t.Fatalf("sent %d requests", n)
	}
	t.Logf("total requests: %d", st.n.Load())
}

func head(b []byte, n int) string {
	s := strings.ReplaceAll(string(b), "\n", " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
