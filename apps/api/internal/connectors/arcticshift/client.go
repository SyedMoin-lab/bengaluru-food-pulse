// Package arcticshift reads Reddit data from the Arctic Shift archive API
// (https://arctic-shift.photon-reddit.com). It never contacts any Reddit
// domain: the shared HTTP client refuses them.
//
// Endpoints used (verified against the API README on 2026-12-09):
//
//	/api/posts/search    subreddit, after, before, sort, limit (1-100), fields
//	/api/comments/search subreddit, link_id, after, before, sort, limit, fields
//	/api/comments/tree   link_id, limit (1-25000); collapsed nodes are kind "more"
//	/api/posts/ids       ids (comma separated, up to 500), fields
package arcticshift

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

// Field lists sent with fields= (always) so responses stay small.
const (
	PostFields    = "id,author,created_utc,subreddit,title,selftext,score,num_comments,url,link_flair_text,over_18,post_hint,retrieved_on"
	CommentFields = "id,author,created_utc,subreddit,body,score,link_id,parent_id,retrieved_on"
)

const (
	// TreeLimit is the comment-tree size requested (the endpoint allows up
	// to 25000; beyond the limit comments collapse into "more" nodes).
	TreeLimit = 1000
	// MinLimit is the smallest page size a timeout may halve down to; a
	// timeout at this size counts as a failure.
	MinLimit = 6
	// IDsPerRequest is the batch size for /api/posts/ids.
	IDsPerRequest = 100
	maxAttempts   = 8
)

// Options configure a Client. BaseURL and HTTP are injectable for tests.
type Options struct {
	BaseURL         string
	HTTP            *http.Client // wrapped with connectors.Guard
	ContactEmail    string
	Gate            *ratelimit.Gate // required: the process-wide Reddit gate
	Config          config.ArcticShift
	Overlap         time.Duration // watermark overlap (1h)
	InitialLookback time.Duration // first run without watermark or date_from
	Log             *slog.Logger
}

// Client is the Arctic Shift connector.
type Client struct {
	base     string
	http     *http.Client
	gate     *ratelimit.Gate
	clock    ratelimit.Clock
	cfg      config.ArcticShift
	overlap  time.Duration
	lookback time.Duration
	log      *slog.Logger
}

var _ connectors.Connector = (*Client)(nil)

// New builds the connector.
func New(o Options) (*Client, error) {
	if o.Gate == nil {
		return nil, errors.New("arcticshift: a rate-limit gate is required")
	}
	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = "https://arctic-shift.photon-reddit.com"
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("arcticshift: bad base url %q", base)
	}
	if connectors.IsForbiddenHost(u.Hostname()) {
		return nil, fmt.Errorf("arcticshift: %w: %s", connectors.ErrForbiddenHost, u.Hostname())
	}
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: o.Config.RequestTimeout.Duration}
	}
	if o.Config.PageLimit <= 0 || o.Config.PageLimit > 100 {
		o.Config.PageLimit = 100
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.InitialLookback <= 0 {
		o.InitialLookback = 7 * 24 * time.Hour
	}
	return &Client{
		base: base, http: connectors.Guard(hc, o.ContactEmail), gate: o.Gate, clock: o.Gate.Clock(),
		cfg: o.Config, overlap: o.Overlap, lookback: o.InitialLookback, log: o.Log,
	}, nil
}

func (c *Client) Platform() model.Platform { return model.Reddit }

// BaseURL returns the API base (for canonical source URLs).
func (c *Client) BaseURL() string { return c.base }

// ---------------------------------------------------------------- request core

// call performs one Arctic Shift GET under every rule: the gate (3s + 0-2s
// jitter, 15/min, 429 holds, breaker), the 2,000/day cap in quota_usage,
// 429 -> hold until reset + 10-30s then half rate for an hour, 403/5xx ->
// backoff 30s/2m/8m and the breaker, and a timeout -> halve the limit.
// limit may be nil for endpoints without one.
func (c *Client) call(ctx context.Context, path string, params url.Values, limit *int, res *model.FetchResult, log *slog.Logger) (json.RawMessage, model.RawPayload, error) {
	var lastErr error
	for range maxAttempts {
		if limit != nil {
			params.Set("limit", strconv.Itoa(*limit))
		}
		u := c.base + path + "?" + params.Encode()
		if err := c.gate.Acquire(ctx); err != nil {
			return nil, model.RawPayload{}, err
		}
		if err := c.gate.Spend(ctx, db.MetricRequests, 1, int64(c.cfg.DailyCap)); err != nil {
			return nil, model.RawPayload{}, err
		}
		res.Requests++
		resp, err := connectors.Get(ctx, c.http, u, c.clock.Now())
		if err != nil {
			if errors.Is(err, connectors.ErrForbiddenHost) {
				return nil, model.RawPayload{}, connectors.Permanent(err)
			}
			if ctx.Err() != nil {
				return nil, model.RawPayload{}, ctx.Err()
			}
			if connectors.IsTimeout(err) && c.halve(limit, log, "client timeout") {
				continue
			}
			lastErr = err
			if ferr := c.gate.Failure(ctx, "network error: "+err.Error(), 0); ferr != nil {
				return nil, model.RawPayload{}, ferr
			}
			continue
		}
		log.Debug("arctic shift response", "url", resp.URL, "status", resp.Status, "bytes", len(resp.Body))
		if resp.Status == http.StatusTooManyRequests {
			d, ok := connectors.RetryAfter(resp.Header, c.clock.Now())
			if err := c.gate.RateLimited(ctx, d, ok); err != nil {
				return nil, model.RawPayload{}, err
			}
			lastErr = errors.New("HTTP 429")
			continue
		}
		if resp.Status != http.StatusOK {
			timedOut := isTimeoutBody(resp.Body)
			if timedOut && c.halve(limit, log, fmt.Sprintf("HTTP %d query timed out", resp.Status)) {
				continue
			}
			if resp.Status == http.StatusForbidden || resp.Status >= 500 || timedOut {
				d, _ := connectors.RetryAfter(resp.Header, c.clock.Now())
				lastErr = fmt.Errorf("HTTP %d: %s", resp.Status, snippet(resp.Body))
				if ferr := c.gate.Failure(ctx, lastErr.Error(), d); ferr != nil {
					return nil, model.RawPayload{}, ferr
				}
				continue
			}
			return nil, model.RawPayload{}, connectors.Permanent(fmt.Errorf("arctic shift %s: HTTP %d: %s", path, resp.Status, snippet(resp.Body)))
		}
		var env struct {
			Data  json.RawMessage `json:"data"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(resp.Body, &env); err != nil {
			lastErr = fmt.Errorf("invalid JSON from %s: %w", path, err)
			if ferr := c.gate.Failure(ctx, lastErr.Error(), 0); ferr != nil {
				return nil, model.RawPayload{}, ferr
			}
			continue
		}
		if msg := errorText(env.Error); msg != "" {
			if isTimeoutBody([]byte(msg)) {
				if c.halve(limit, log, msg) {
					continue
				}
				lastErr = errors.New(msg)
				if ferr := c.gate.Failure(ctx, "query timed out at minimum limit", 0); ferr != nil {
					return nil, model.RawPayload{}, ferr
				}
				continue
			}
			return nil, model.RawPayload{}, connectors.Permanent(fmt.Errorf("arctic shift %s: %s", path, msg))
		}
		if err := c.gate.Success(ctx); err != nil {
			return nil, model.RawPayload{}, err
		}
		return env.Data, model.RawPayload{URL: resp.URL, MIME: resp.MIME, Body: resp.Body, HTTPStatus: resp.Status, FetchedAt: resp.FetchedAt}, nil
	}
	return nil, model.RawPayload{}, fmt.Errorf("arctic shift %s: gave up after %d attempts: %v", path, maxAttempts, lastErr)
}

// halve halves *limit after a timeout; false when already at MinLimit.
func (c *Client) halve(limit *int, log *slog.Logger, why string) bool {
	if limit == nil || *limit <= MinLimit {
		return false
	}
	*limit = max(MinLimit, *limit/2)
	log.Warn("arctic shift timeout; halving limit", "reason", why, "limit", *limit)
	return true
}

func isTimeoutBody(b []byte) bool {
	s := strings.ToLower(string(b[:min(len(b), 2048)]))
	return strings.Contains(s, "timed out") || strings.Contains(s, "timeout")
}

func errorText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// ---------------------------------------------------------------- JSON shapes

// flexTime reads epoch seconds given as a number or a numeric string.
type flexTime struct{ time.Time }

func (f *flexTime) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		return nil
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t, perr := time.Parse(time.RFC3339, s)
		if perr != nil {
			return fmt.Errorf("created_utc %q: %w", s, err)
		}
		f.Time = t
		return nil
	}
	f.Time = time.Unix(int64(n), 0).UTC()
	return nil
}

type post struct {
	ID            string   `json:"id"`
	Author        string   `json:"author"`
	CreatedUTC    flexTime `json:"created_utc"`
	Subreddit     string   `json:"subreddit"`
	Title         string   `json:"title"`
	Selftext      string   `json:"selftext"`
	Score         *int64   `json:"score"`
	NumComments   *int64   `json:"num_comments"`
	URL           string   `json:"url"`
	LinkFlairText *string  `json:"link_flair_text"`
	Over18        *bool    `json:"over_18"`
	PostHint      string   `json:"post_hint"`
	RetrievedOn   flexTime `json:"retrieved_on"`
}

type comment struct {
	ID          string          `json:"id"`
	Author      string          `json:"author"`
	CreatedUTC  flexTime        `json:"created_utc"`
	Subreddit   string          `json:"subreddit"`
	Body        string          `json:"body"`
	Score       *int64          `json:"score"`
	LinkID      string          `json:"link_id"`
	ParentID    string          `json:"parent_id"`
	RetrievedOn flexTime        `json:"retrieved_on"`
	Replies     json.RawMessage `json:"replies"`
}

// ---------------------------------------------------------------- mapping

func fullname(prefix, id string) string {
	if strings.HasPrefix(id, prefix) {
		return id
	}
	return prefix + id
}

func bareID(id string) string {
	if i := strings.IndexByte(id, '_'); i == 2 {
		return id[3:]
	}
	return id
}

// NormalizeSubreddit strips r/ prefixes and slashes.
func NormalizeSubreddit(v string) string {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "r/"), "R/")
	return strings.Trim(s, "/")
}

func postURL(sub, id string) string {
	return "https://www.reddit.com/r/" + sub + "/comments/" + bareID(id) + "/"
}

var imageExt = []string{".jpg", ".jpeg", ".png", ".gif", ".webp"}

func (c *Client) postItem(p post, via, source string, payloadIdx int, fetchedAt time.Time) model.FetchedItem {
	sub := p.Subreddit
	m := map[string]any{"subreddit": sub}
	if p.Score != nil {
		m["score"] = *p.Score
	}
	if p.NumComments != nil {
		m["num_comments"] = *p.NumComments
	}
	if p.LinkFlairText != nil && *p.LinkFlairText != "" {
		m["flair"] = *p.LinkFlairText
	}
	if p.Over18 != nil {
		m["over_18"] = *p.Over18
	}
	if !p.RetrievedOn.IsZero() {
		m["retrieved_on"] = p.RetrievedOn.Format(time.RFC3339)
	}
	created := p.CreatedUTC.Time
	// Fetched 48h+ after creation: this already is the final score, so the
	// 48h re-fetch is not needed.
	if !created.IsZero() && fetchedAt.Sub(created) >= c.cfg.RefetchAfter.Duration {
		m["final_at"] = fetchedAt.UTC().Format(time.RFC3339)
	}
	it := model.FetchedItem{
		Platform: model.Reddit, ExternalID: fullname("t3_", p.ID), Kind: model.ItemPost,
		URL: postURL(sub, p.ID), Title: p.Title, Body: p.Selftext, BodyFormat: model.FormatMarkdown,
		AuthorHandle: p.Author, Metrics: m,
		DiscoveredVia: via, Query: strings.ToLower(sub), SourceURL: source, PayloadIndex: payloadIdx,
	}
	if !created.IsZero() {
		t := created
		it.PublishedAt = &t
	}
	if link := strings.TrimSpace(p.URL); link != "" {
		if lu, err := url.Parse(link); err == nil && lu.Host != "" {
			switch {
			case isImage(p.PostHint, lu.Path):
				// May be an i.redd.it URL: stored as a reference, never fetched here.
				it.Images = []string{link}
			case !connectors.IsForbiddenHost(lu.Hostname()):
				it.Links = []string{link} // self posts point back to reddit.com: not a link
			}
		}
	}
	return it
}

func isImage(hint, path string) bool {
	if hint == "image" {
		return true
	}
	p := strings.ToLower(path)
	for _, e := range imageExt {
		if strings.HasSuffix(p, e) {
			return true
		}
	}
	return false
}

func (c *Client) commentItem(cm comment, postFull, sub string, depth int, via, source string, payloadIdx int) model.FetchedItem {
	if sub == "" {
		sub = cm.Subreddit
	}
	m := map[string]any{"subreddit": cm.Subreddit, "depth": depth}
	if cm.Score != nil {
		m["score"] = *cm.Score
	}
	if cm.ParentID != "" {
		m["parent_id"] = cm.ParentID
	}
	if !cm.RetrievedOn.IsZero() {
		m["retrieved_on"] = cm.RetrievedOn.Format(time.RFC3339)
	}
	if postFull == "" {
		postFull = fullname("t3_", cm.LinkID)
	}
	it := model.FetchedItem{
		Platform: model.Reddit, ExternalID: fullname("t1_", cm.ID), Kind: model.ItemComment,
		ParentExternalID: postFull,
		URL:              "https://www.reddit.com/r/" + sub + "/comments/" + bareID(postFull) + "/comment/" + bareID(cm.ID) + "/",
		Body:             cm.Body, BodyFormat: model.FormatMarkdown, AuthorHandle: cm.Author, Metrics: m,
		DiscoveredVia: via, Query: strings.ToLower(sub), SourceURL: source, PayloadIndex: payloadIdx,
	}
	if !cm.CreatedUTC.IsZero() {
		t := cm.CreatedUTC.Time
		it.PublishedAt = &t
	}
	return it
}
