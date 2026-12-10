// Package youtube is the YouTube Data API v3 connector (API key only).
//
// Quota (verified on developers.google.com/youtube/v3/determine_quota_cost,
// 2026-12-09): channels.list, playlistItems.list, videos.list,
// commentThreads.list and comments.list cost 1 unit each from the
// 10,000-unit daily pool; search.list has its own bucket of 100 calls a day
// at 1 per call. Every request is charged before it is sent, because invalid
// requests also cost quota. Our counters use the IST day (config.Day); the
// provider resets at midnight Pacific, so a provider quotaExceeded holds the
// platform until the next Pacific midnight.
package youtube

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
	"sync"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

const (
	maxAttempts  = 6
	maxPerPage   = 50  // playlistItems / search maxResults
	idsPerCall   = 50  // videos.list and comments.list id batches
	commentsPage = 100 // commentThreads maxResults (1-100)
	regionCode   = "IN"
)

// Options configure the connector. BaseURL and HTTP are injectable.
type Options struct {
	BaseURL      string
	APIKey       string
	HTTP         *http.Client
	ContactEmail string
	Gate         *ratelimit.Gate // required: the process-wide YouTube gate
	Config       config.YouTube
	Incremental  config.Incremental
	Log          *slog.Logger
}

// Client is the YouTube connector.
type Client struct {
	base  string
	key   string
	http  *http.Client
	gate  *ratelimit.Gate
	clock ratelimit.Clock
	cfg   config.YouTube
	inc   config.Incremental
	log   *slog.Logger

	mu      sync.Mutex
	uploads map[string]string // channel target value -> uploads playlist id
}

var _ connectors.Connector = (*Client)(nil)

// New builds the connector; it returns connectors.ErrNotConfigured without a key.
func New(o Options) (*Client, error) {
	if strings.TrimSpace(o.APIKey) == "" {
		return nil, connectors.NotConfigured(model.YouTube, "YOUTUBE_API_KEY")
	}
	if o.Gate == nil {
		return nil, errors.New("youtube: a rate-limit gate is required")
	}
	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = "https://www.googleapis.com/youtube/v3"
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	if o.Config.CommentPagesPerVideo < 0 {
		o.Config.CommentPagesPerVideo = 0
	}
	return &Client{
		base: base, key: o.APIKey, http: connectors.Guard(hc, o.ContactEmail), gate: o.Gate, clock: o.Gate.Clock(),
		cfg: o.Config, inc: o.Incremental, log: o.Log, uploads: map[string]string{},
	}, nil
}

func (c *Client) Platform() model.Platform { return model.YouTube }

// BaseURL returns the API base (snapshots of YouTube data start with it).
func (c *Client) BaseURL() string { return c.base }

// APIError is a non-2xx YouTube response.
type APIError struct {
	Status  int
	Reason  string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("youtube API HTTP %d %s: %s", e.Status, e.Reason, e.Message)
}

func parseAPIError(status int, body []byte) *APIError {
	var env struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	e := &APIError{Status: status}
	if json.Unmarshal(body, &env) == nil {
		e.Message = env.Error.Message
		if len(env.Error.Errors) > 0 {
			e.Reason = env.Error.Errors[0].Reason
		} else if len(env.Error.Details) > 0 {
			e.Reason = env.Error.Details[0].Reason
		}
	}
	if e.Message == "" {
		e.Message = strings.TrimSpace(string(body[:min(len(body), 200)]))
	}
	return e
}

// nextPacificMidnight is when the provider's daily quota resets.
func nextPacificMidnight(t time.Time) time.Time {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PST", -8*3600)
	}
	return ratelimit.NextMidnight(t, loc)
}

// call sends one GET. search=true charges the search.list bucket
// (search_calls, 100/day) instead of the 10,000-unit pool. Non-2xx
// responses that are not rate limits or server errors come back as *APIError.
func (c *Client) call(ctx context.Context, endpoint string, params url.Values, search bool, res *model.FetchResult, log *slog.Logger) (*connectors.Response, error) {
	var lastErr error
	for range maxAttempts {
		if err := c.gate.Acquire(ctx); err != nil {
			return nil, err
		}
		if search {
			if err := c.gate.Spend(ctx, db.MetricSearchCalls, 1, int64(c.cfg.SearchCallsPerDay)); err != nil {
				return nil, err
			}
		} else {
			if err := c.gate.Spend(ctx, db.MetricUnits, 1, int64(c.cfg.DailyUnits)); err != nil {
				return nil, err
			}
			res.Units++
		}
		res.Requests++
		q := url.Values{}
		for k, v := range params {
			q[k] = v
		}
		q.Set("key", c.key)
		resp, err := connectors.Get(ctx, c.http, c.base+endpoint+"?"+q.Encode(), c.clock.Now(), c.key)
		if err != nil {
			if errors.Is(err, connectors.ErrForbiddenHost) {
				return nil, connectors.Permanent(err)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			if ferr := c.gate.Failure(ctx, "network error: "+err.Error(), 0); ferr != nil {
				return nil, ferr
			}
			continue
		}
		log.Debug("youtube response", "url", resp.URL, "status", resp.Status, "bytes", len(resp.Body))
		if resp.Status == http.StatusOK {
			if err := c.gate.Success(ctx); err != nil {
				return nil, err
			}
			return resp, nil
		}
		ae := parseAPIError(resp.Status, resp.Body)
		ae.Message = connectors.RedactText(ae.Message, c.key)
		switch {
		case ae.Reason == "quotaExceeded" || ae.Reason == "dailyLimitExceeded":
			return nil, c.gate.Block(ctx, ratelimit.KindQuota, nextPacificMidnight(c.clock.Now()),
				"YouTube reported quotaExceeded (provider quota resets at midnight Pacific)")
		case resp.Status == http.StatusTooManyRequests || ae.Reason == "rateLimitExceeded" || ae.Reason == "userRateLimitExceeded":
			d, ok := connectors.RetryAfter(resp.Header, c.clock.Now())
			if err := c.gate.RateLimited(ctx, d, ok); err != nil {
				return nil, err
			}
			lastErr = ae
			continue
		case resp.Status >= 500:
			d, _ := connectors.RetryAfter(resp.Header, c.clock.Now())
			lastErr = ae
			if ferr := c.gate.Failure(ctx, ae.Error(), d); ferr != nil {
				return nil, ferr
			}
			continue
		default:
			return nil, ae
		}
	}
	return nil, fmt.Errorf("youtube %s: gave up after %d attempts: %v", endpoint, maxAttempts, lastErr)
}

func isAPIError(err error, status int, reasons ...string) bool {
	var ae *APIError
	if !errors.As(err, &ae) || (status != 0 && ae.Status != status) {
		return false
	}
	if len(reasons) == 0 {
		return true
	}
	for _, r := range reasons {
		if ae.Reason == r {
			return true
		}
	}
	return false
}

// permanentIfAPI marks 4xx API errors as permanent (bad key, bad target).
func permanentIfAPI(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 {
		return connectors.Permanent(err)
	}
	return err
}

func payloadOf(r *connectors.Response) model.RawPayload {
	return model.RawPayload{URL: r.URL, MIME: r.MIME, Body: r.Body, HTTPStatus: r.Status, FetchedAt: r.FetchedAt}
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func parseCount(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}
