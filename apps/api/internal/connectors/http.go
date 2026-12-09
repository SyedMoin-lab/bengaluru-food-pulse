package connectors

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Product is the User-Agent product token.
const Product = "bengaluru-food-pulse/0.1"

// UserAgent returns the honest User-Agent: "bengaluru-food-pulse/0.1 (+mailto:<email>)",
// or "bengaluru-food-pulse/0.1 (contact not configured)" when CONTACT_EMAIL is empty.
func UserAgent(contactEmail string) string {
	e := strings.TrimSpace(contactEmail)
	if e == "" || strings.ContainsAny(e, "()\r\n") {
		return Product + " (contact not configured)"
	}
	return Product + " (+mailto:" + e + ")"
}

// blockedDomains may never be contacted: Reddit data comes only from the
// Arctic Shift archive.
var blockedDomains = []string{"reddit.com", "redd.it", "reddit.app.link", "redditmedia.com", "redditstatic.com"}

// ErrForbiddenHost is returned (without sending anything) for Reddit hosts.
var ErrForbiddenHost = errors.New("request to a reddit domain refused (Reddit data comes only from Arctic Shift)")

// IsForbiddenHost reports whether host is, or is a subdomain of, a Reddit
// domain. Matching is by DNS label, so arctic-shift.photon-reddit.com (whose
// name merely ends in the letters "reddit.com") is allowed.
func IsForbiddenHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if hp, _, err := net.SplitHostPort(h); err == nil {
		h = hp
	}
	h = strings.Trim(h, "[]")
	h = strings.TrimSuffix(h, ".")
	for _, d := range blockedDomains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// guardTransport refuses Reddit hosts and sets the User-Agent on every
// request, including redirects (which pass through the transport again).
type guardTransport struct {
	base http.RoundTripper
	ua   string
}

func (t *guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if IsForbiddenHost(req.URL.Hostname()) {
		return nil, fmt.Errorf("%w: %s", ErrForbiddenHost, req.URL.Hostname())
	}
	r := req.Clone(req.Context())
	r.Header.Set("User-Agent", t.ua)
	return t.base.RoundTrip(r)
}

// NewHTTPClient returns the shared client every connector uses: Reddit
// guard, honest User-Agent, timeout. base may be nil (default transport).
func NewHTTPClient(timeout time.Duration, contactEmail string, base http.RoundTripper) *http.Client {
	return Guard(&http.Client{Timeout: timeout, Transport: base}, contactEmail)
}

// Guard returns a copy of c whose transport enforces the Reddit guard and
// User-Agent. Connectors call it on any client they are given, so a caller
// cannot bypass the guard by passing its own client.
func Guard(c *http.Client, contactEmail string) *http.Client {
	if c == nil {
		c = &http.Client{}
	}
	cp := *c
	base := cp.Transport
	if g, ok := base.(*guardTransport); ok {
		base = g.base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	cp.Transport = &guardTransport{base: base, ua: UserAgent(contactEmail)}
	prev := c.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if IsForbiddenHost(req.URL.Hostname()) {
			return fmt.Errorf("%w: redirect to %s", ErrForbiddenHost, req.URL.Hostname())
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		return nil
	}
	return &cp
}

// secretParams are query parameters that carry credentials.
var secretParams = map[string]bool{
	"key": true, "api_key": true, "apikey": true, "access_token": true, "appsecret_proof": true,
	"client_secret": true, "client_id": true, "token": true, "refresh_token": true, "password": true,
	"secret": true, "signature": true, "sig": true, "code": true, "fb_exchange_token": true,
}

// volatileParams change between requests for the same source (paging and
// time windows); canonical source URLs drop them so discoveries dedupe.
var volatileParams = map[string]bool{
	"pagetoken": true, "after": true, "before": true, "cursor": true, "publishedafter": true,
	"publishedbefore": true, "limit": true, "maxresults": true, "since": true, "until": true,
}

// RedactURL removes credentials (query secrets and userinfo) from a URL.
// Unparseable input loses its whole query string.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexByte(raw, '?'); i >= 0 {
			return raw[:i]
		}
		return raw
	}
	u.User = nil
	q := u.Query()
	changed := false
	for k := range q {
		if secretParams[strings.ToLower(k)] {
			q.Del(k)
			changed = true
		}
	}
	if changed {
		u.RawQuery = encodeSorted(q)
	}
	u.Fragment = ""
	return u.String()
}

// CanonicalSourceURL is RedactURL minus volatile paging/time parameters,
// with the query sorted: the stable item_sources.source_url of a source.
func CanonicalSourceURL(raw string) string {
	u, err := url.Parse(RedactURL(raw))
	if err != nil {
		return RedactURL(raw)
	}
	q := u.Query()
	for k := range q {
		if volatileParams[strings.ToLower(k)] {
			q.Del(k)
		}
	}
	u.RawQuery = encodeSorted(q)
	return u.String()
}

func encodeSorted(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range q[k] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	return b.String()
}

// RedactText replaces every occurrence of the given secrets in s.
func RedactText(s string, secrets ...string) string {
	for _, sec := range secrets {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	return s
}

// RetryAfter reads how long to wait from Retry-After (seconds or HTTP date),
// X-RateLimit-Reset (seconds until reset per the Arctic Shift docs; values
// that look like epoch seconds are treated as a timestamp) or
// X-RateLimit-Reset-At (timestamp). ok is false when none is usable.
func RetryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
			return time.Duration(n * float64(time.Second)), true
		}
		if t, err := http.ParseTime(v); err == nil {
			return max(0, t.Sub(now)), true
		}
	}
	if v := strings.TrimSpace(h.Get("X-RateLimit-Reset")); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
			if n > 1e9 { // an epoch timestamp, not a delta
				return max(0, epoch(n).Sub(now)), true
			}
			return time.Duration(n * float64(time.Second)), true
		}
	}
	if v := strings.TrimSpace(h.Get("X-RateLimit-Reset-At")); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
			return max(0, epoch(n).Sub(now)), true
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC1123, time.RFC1123Z} {
			if t, err := time.Parse(layout, v); err == nil {
				return max(0, t.Sub(now)), true
			}
		}
	}
	return 0, false
}

func epoch(n float64) time.Time {
	if n > 1e12 { // milliseconds
		return time.UnixMilli(int64(n))
	}
	return time.Unix(int64(n), 0)
}

// Response is one fetched HTTP response.
type Response struct {
	Status    int
	Header    http.Header
	Body      []byte
	MIME      string
	URL       string // redacted request URL
	FetchedAt time.Time
}

// MaxBody caps response bodies.
const MaxBody = 32 << 20

// Get sends a GET and reads the body. Errors never contain credentials: the
// URL inside *url.Error is redacted and secrets are scrubbed from the text.
func Get(ctx context.Context, c *http.Client, rawURL string, now time.Time, secrets ...string) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New(RedactText("build request: "+err.Error(), secrets...))
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			ue.URL = RedactURL(ue.URL)
		}
		if errors.Is(err, ErrForbiddenHost) {
			return nil, err
		}
		return nil, &netError{msg: RedactText(err.Error(), secrets...), err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody))
	if err != nil {
		return nil, &netError{msg: RedactText("read body: "+err.Error(), secrets...), err: err}
	}
	mt := "application/json"
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if m, _, err := mime.ParseMediaType(ct); err == nil {
			mt = m
		}
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: body, MIME: mt, URL: RedactURL(rawURL), FetchedAt: now}, nil
}

// netError is a transport failure (connection refused, timeout, reset).
type netError struct {
	msg string
	err error
}

func (e *netError) Error() string { return e.msg }
func (e *netError) Unwrap() error { return e.err }

// IsTimeout reports whether err is a client-side timeout.
func IsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var te interface{ Timeout() bool }
	return errors.As(err, &te) && te.Timeout()
}

// IsNetError reports whether err is a transport failure from Get.
func IsNetError(err error) bool {
	var ne *netError
	return errors.As(err, &ne)
}
