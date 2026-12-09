package connectors

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsForbiddenHost(t *testing.T) {
	cases := map[string]bool{
		"reddit.com":                       true,
		"www.reddit.com":                   true,
		"old.reddit.com":                   true,
		"OLD.Reddit.COM":                   true,
		"oauth.reddit.com:443":             true,
		"reddit.com.":                      true,
		"redd.it":                          true,
		"i.redd.it":                        true,
		"preview.redd.it":                  true,
		"reddit.app.link":                  true,
		"x.reddit.app.link":                true,
		"redditmedia.com":                  true,
		"styles.redditmedia.com":           true,
		"redditstatic.com":                 true,
		"www.redditstatic.com":             true,
		"arctic-shift.photon-reddit.com":   false, // ends in the letters "reddit.com" but is another domain
		"photon-reddit.com":                false,
		"notreddit.com":                    false,
		"reddit.com.evil.example":          false,
		"www.googleapis.com":               false,
		"graph.facebook.com":               false,
		"127.0.0.1:8080":                   false,
		"[::1]:8080":                       false,
		"youtube.com":                      false,
		"myredd.it":                        false,
		"arctic-shift.photon-reddit.com:4": false,
	}
	for host, want := range cases {
		if got := IsForbiddenHost(host); got != want {
			t.Errorf("IsForbiddenHost(%q) = %v, want %v", host, got, want)
		}
	}
}

type countingTransport struct{ n atomic.Int64 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return nil, errors.New("countingTransport: no network in tests")
}

func TestGuardRefusesRedditWithoutSending(t *testing.T) {
	ct := &countingTransport{}
	c := NewHTTPClient(5*time.Second, "", ct)
	for _, u := range []string{
		"https://www.reddit.com/r/bangalore/new.json",
		"https://old.reddit.com/r/bangalore",
		"https://redd.it/abc",
		"https://i.redd.it/x.jpg",
		"https://reddit.app.link/x",
		"https://www.redditmedia.com/x",
		"https://www.redditstatic.com/x.png",
	} {
		_, err := Get(context.Background(), c, u, time.Now())
		if !errors.Is(err, ErrForbiddenHost) {
			t.Errorf("Get(%s) err = %v, want ErrForbiddenHost", u, err)
		}
	}
	if n := ct.n.Load(); n != 0 {
		t.Fatalf("transport called %d times for reddit hosts, want 0", n)
	}
}

func TestGuardCannotBeBypassedWithOwnClient(t *testing.T) {
	ct := &countingTransport{}
	raw := &http.Client{Transport: ct}
	c := Guard(raw, "ops@example.com")
	if _, err := c.Get("https://www.reddit.com/"); !errors.Is(err, ErrForbiddenHost) {
		t.Fatalf("err = %v, want ErrForbiddenHost", err)
	}
	// Guarding twice keeps a single guard layer and still refuses.
	c2 := Guard(c, "")
	if _, err := c2.Get("https://old.reddit.com/"); !errors.Is(err, ErrForbiddenHost) {
		t.Fatalf("double guard err = %v", err)
	}
	if ct.n.Load() != 0 {
		t.Fatal("reddit request reached the transport")
	}
}

func TestGuardRefusesRedirectToReddit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://www.reddit.com/r/bangalore/", http.StatusFound)
	}))
	defer srv.Close()
	c := NewHTTPClient(5*time.Second, "", nil)
	_, err := Get(context.Background(), c, srv.URL+"/go", time.Now())
	if !errors.Is(err, ErrForbiddenHost) {
		t.Fatalf("err = %v, want ErrForbiddenHost on redirect", err)
	}
}

func TestGuardAllowsArcticShiftLikeHostsAndSetsUA(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	c := NewHTTPClient(5*time.Second, "ops@example.com", nil)
	resp, err := Get(context.Background(), c, srv.URL+"/api/posts/search?subreddit=bangalore", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || resp.MIME != "application/json" {
		t.Fatalf("status %d mime %q", resp.Status, resp.MIME)
	}
	if gotUA != "bengaluru-food-pulse/0.1 (+mailto:ops@example.com)" {
		t.Fatalf("UA = %q", gotUA)
	}
}

func TestUserAgent(t *testing.T) {
	if got := UserAgent(""); got != "bengaluru-food-pulse/0.1 (contact not configured)" {
		t.Fatalf("empty: %q", got)
	}
	if got := UserAgent("  a@b.c "); got != "bengaluru-food-pulse/0.1 (+mailto:a@b.c)" {
		t.Fatalf("email: %q", got)
	}
	if got := UserAgent("a@b.c)\r\nX: y"); got != "bengaluru-food-pulse/0.1 (contact not configured)" {
		t.Fatalf("header injection: %q", got)
	}
}

func TestRedactURL(t *testing.T) {
	in := "https://user:pw@www.googleapis.com/youtube/v3/videos?id=a,b&key=SECRETKEY123&part=snippet#frag"
	got := RedactURL(in)
	for _, bad := range []string{"SECRETKEY123", "key=", "user", "pw@", "frag"} {
		if strings.Contains(got, bad) {
			t.Fatalf("RedactURL kept %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "part=snippet") || !strings.Contains(got, "id=a%2Cb") {
		t.Fatalf("RedactURL dropped normal params: %s", got)
	}
	g := RedactURL("https://graph.facebook.com/v27.0/123?fields=x&access_token=EAAB&appsecret_proof=abc")
	if strings.Contains(g, "EAAB") || strings.Contains(g, "appsecret_proof") || strings.Contains(g, "access_token") {
		t.Fatalf("graph not redacted: %s", g)
	}
	if got := RedactURL("https://example.com/%zz?key=SECRET"); strings.Contains(got, "SECRET") {
		t.Fatalf("unparseable not redacted: %s", got)
	}
}

func TestCanonicalSourceURL(t *testing.T) {
	a := CanonicalSourceURL("https://www.googleapis.com/youtube/v3/search?q=biryani&pageToken=CAoQAA&key=K1234&publishedAfter=2026-01-01T00:00:00Z&maxResults=50&part=snippet")
	b := CanonicalSourceURL("https://www.googleapis.com/youtube/v3/search?part=snippet&key=OTHERKEY&q=biryani")
	if a != b {
		t.Fatalf("canonical urls differ:\n%s\n%s", a, b)
	}
	if strings.Contains(a, "key=") || strings.Contains(a, "pageToken") || strings.Contains(a, "publishedAfter") {
		t.Fatalf("canonical kept volatile or secret params: %s", a)
	}
	c := CanonicalSourceURL("https://arctic-shift.photon-reddit.com/api/posts/search?subreddit=bangalore&after=1700000000&before=1&limit=100&sort=asc")
	if c != "https://arctic-shift.photon-reddit.com/api/posts/search?sort=asc&subreddit=bangalore" {
		t.Fatalf("arctic canonical = %s", c)
	}
}

func TestRedactText(t *testing.T) {
	got := RedactText("GET https://x/?key=AIzaSECRET failed: AIzaSECRET bad", "AIzaSECRET", "ab")
	if strings.Contains(got, "AIzaSECRET") {
		t.Fatalf("secret kept: %s", got)
	}
}

func TestGetErrorsAreRedacted(t *testing.T) {
	c := NewHTTPClient(time.Second, "", &countingTransport{})
	_, err := Get(context.Background(), c, "https://www.googleapis.com/youtube/v3/videos?id=x&key=AIzaVERYSECRET", time.Now(), "AIzaVERYSECRET")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "AIzaVERYSECRET") {
		t.Fatalf("error leaks key: %v", err)
	}
	if !IsNetError(err) {
		t.Fatalf("want net error, got %T %v", err, err)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	h := func(k, v string) http.Header { x := http.Header{}; x.Set(k, v); return x }
	cases := []struct {
		h    http.Header
		want time.Duration
		ok   bool
	}{
		{h("Retry-After", "30"), 30 * time.Second, true},
		{h("Retry-After", now.Add(2*time.Minute).Format(http.TimeFormat)), 2 * time.Minute, true},
		{h("X-RateLimit-Reset", "42"), 42 * time.Second, true},
		{h("X-RateLimit-Reset", "1.5"), 1500 * time.Millisecond, true},
		{h("X-RateLimit-Reset", "1796810460"), time.Unix(1796810460, 0).Sub(now), true},
		{h("X-RateLimit-Reset-At", now.Add(90*time.Second).Format(time.RFC3339)), 90 * time.Second, true},
		{h("X-RateLimit-Reset-At", "1796810460"), time.Unix(1796810460, 0).Sub(now), true},
		{http.Header{}, 0, false},
		{h("Retry-After", "soon"), 0, false},
	}
	for i, c := range cases {
		got, ok := RetryAfter(c.h, now)
		if ok != c.ok || got != c.want {
			t.Errorf("case %d: got %v,%v want %v,%v", i, got, ok, c.want, c.ok)
		}
	}
}
