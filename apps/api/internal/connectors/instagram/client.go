// Package instagram reads public Business/Creator accounts through the
// Instagram Graph API Business Discovery field (and, behind a config flag
// that is off by default, hashtag recent media, which needs Meta App Review
// for "Instagram Public Content Access").
//
// Verified on developers.facebook.com (2026-12-09): the newest Graph API
// version is v27.0 (introduced November 4, 2026); Business Discovery is
// GET /<IG_USER_ID>?fields=business_discovery.username(<USERNAME>){...} with
// a cursor-paginated /media edge (before/after cursors, no next/previous);
// media fields id, caption, comments_count, like_count, media_type,
// media_product_type, media_url, permalink, thumbnail_url, timestamp,
// username, view_count; Business Discovery and Hashtag Search fall under the
// Platform Rate Limit (200 calls per user per rolling hour); throttling error
// codes 4, 17, 32, 613 and 80002.
package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

// DefaultGraphVersion is used when instagram.graph_version is empty.
const DefaultGraphVersion = "v27.0"

// Field lists.
const (
	MediaFields        = "id,caption,comments_count,like_count,media_type,media_product_type,media_url,permalink,thumbnail_url,timestamp,username,view_count"
	HashtagMediaFields = "id,caption,comments_count,like_count,media_type,media_url,permalink,timestamp"
	maxAttempts        = 6
	hashtagPageMax     = 50
)

var (
	usernameRe = regexp.MustCompile(`^[A-Za-z0-9._]{1,30}$`)
	cursorRe   = regexp.MustCompile(`^[A-Za-z0-9_\-=]+$`)
	hashtagRe  = regexp.MustCompile(`^[\p{L}\p{N}_]{1,100}$`)
)

// Options configure the connector. BaseURL and HTTP are injectable.
type Options struct {
	BaseURL      string
	Version      string
	AccountID    string // IG_BUSINESS_ACCOUNT_ID
	Token        string // META_ACCESS_TOKEN
	HTTP         *http.Client
	ContactEmail string
	Gate         *ratelimit.Gate // required: the process-wide Instagram gate
	Config       config.Instagram
	Incremental  config.Incremental
	Log          *slog.Logger
}

// Client is the Instagram connector.
type Client struct {
	base    string
	version string
	account string
	token   string
	http    *http.Client
	gate    *ratelimit.Gate
	clock   ratelimit.Clock
	cfg     config.Instagram
	inc     config.Incremental
	log     *slog.Logger

	mu       sync.Mutex
	hashtags map[string]string
}

var _ connectors.Connector = (*Client)(nil)

// New builds the connector; without a token and account id it returns
// connectors.ErrNotConfigured.
func New(o Options) (*Client, error) {
	if strings.TrimSpace(o.Token) == "" || strings.TrimSpace(o.AccountID) == "" {
		return nil, connectors.NotConfigured(model.Instagram, "META_ACCESS_TOKEN and IG_BUSINESS_ACCOUNT_ID")
	}
	if o.Gate == nil {
		return nil, errors.New("instagram: a rate-limit gate is required")
	}
	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = "https://graph.facebook.com"
	}
	v := strings.TrimSpace(o.Version)
	if v == "" {
		v = DefaultGraphVersion
	}
	if o.Config.MediaLimit <= 0 {
		o.Config.MediaLimit = 25
	}
	if o.Config.CallsPerHour <= 0 {
		o.Config.CallsPerHour = 200
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		base: base, version: v, account: o.AccountID, token: o.Token, http: connectors.Guard(hc, o.ContactEmail),
		gate: o.Gate, clock: o.Gate.Clock(), cfg: o.Config, inc: o.Incremental, log: o.Log, hashtags: map[string]string{},
	}, nil
}

func (c *Client) Platform() model.Platform { return model.Instagram }

// GraphError is a Graph API error response.
type GraphError struct {
	Status  int
	Code    int    `json:"code"`
	Subcode int    `json:"error_subcode"`
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (e *GraphError) Error() string {
	return fmt.Sprintf("instagram graph HTTP %d code %d/%d %s: %s", e.Status, e.Code, e.Subcode, e.Type, e.Message)
}

func parseGraphError(status int, body []byte) *GraphError {
	var env struct {
		Error *GraphError `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil && env.Error != nil {
		env.Error.Status = status
		return env.Error
	}
	return &GraphError{Status: status, Message: strings.TrimSpace(string(body[:min(len(body), 200)]))}
}

func isThrottle(code int) bool {
	switch code {
	case 4, 17, 32, 613, 80002:
		return true
	}
	return false
}

// regainAfter reads estimated_time_to_regain_access (minutes) from the
// X-Business-Use-Case-Usage header, if present.
func regainAfter(h http.Header) (time.Duration, bool) {
	v := h.Get("X-Business-Use-Case-Usage")
	if v == "" {
		return 0, false
	}
	var usage map[string][]struct {
		Minutes int `json:"estimated_time_to_regain_access"`
	}
	if json.Unmarshal([]byte(v), &usage) != nil {
		return 0, false
	}
	best := 0
	for _, list := range usage {
		for _, u := range list {
			best = max(best, u.Minutes)
		}
	}
	if best <= 0 {
		return 0, false
	}
	return time.Duration(best) * time.Minute, true
}

// call sends one Graph GET (counted against the hourly cap and the daily
// total). Errors never contain the access token.
func (c *Client) call(ctx context.Context, path string, params url.Values, res *model.FetchResult, log *slog.Logger) (*connectors.Response, error) {
	var lastErr error
	for range maxAttempts {
		if err := c.gate.Acquire(ctx); err != nil {
			return nil, err
		}
		if err := c.gate.SpendHourly(ctx, 1, int64(c.cfg.CallsPerHour)); err != nil {
			return nil, err
		}
		if err := c.gate.Spend(ctx, db.MetricRequests, 1, 0); err != nil {
			return nil, err
		}
		res.Requests++
		q := url.Values{}
		for k, v := range params {
			q[k] = v
		}
		q.Set("access_token", c.token)
		raw := c.base + "/" + c.version + path + "?" + q.Encode()
		resp, err := connectors.Get(ctx, c.http, raw, c.clock.Now(), c.token)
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
		log.Debug("instagram response", "url", resp.URL, "status", resp.Status, "bytes", len(resp.Body))
		if resp.Status == http.StatusOK {
			if err := c.gate.Success(ctx); err != nil {
				return nil, err
			}
			return resp, nil
		}
		ge := parseGraphError(resp.Status, resp.Body)
		ge.Message = connectors.RedactText(ge.Message, c.token)
		switch {
		case resp.Status == http.StatusTooManyRequests || isThrottle(ge.Code):
			d, ok := connectors.RetryAfter(resp.Header, c.clock.Now())
			if !ok {
				d, ok = regainAfter(resp.Header)
			}
			if !ok {
				d, ok = ratelimit.NextHour(c.clock.Now(), c.gate.Config().Location).Sub(c.clock.Now()), true
			}
			if err := c.gate.RateLimited(ctx, d, ok); err != nil {
				return nil, err
			}
			lastErr = ge
			continue
		case resp.Status >= 500 || ge.Code == 1 || ge.Code == 2:
			d, _ := connectors.RetryAfter(resp.Header, c.clock.Now())
			lastErr = ge
			if ferr := c.gate.Failure(ctx, ge.Error(), d); ferr != nil {
				return nil, ferr
			}
			continue
		default:
			return nil, connectors.Permanent(ge)
		}
	}
	return nil, fmt.Errorf("instagram %s: gave up after %d attempts: %v", path, maxAttempts, lastErr)
}

func payloadOf(r *connectors.Response) model.RawPayload {
	return model.RawPayload{URL: r.URL, MIME: r.MIME, Body: r.Body, HTTPStatus: r.Status, FetchedAt: r.FetchedAt}
}

// Graph timestamps look like 2026-12-01T10:00:00+0000.
func parseTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02T15:04:05-0700", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

type media struct {
	ID               string `json:"id"`
	Caption          string `json:"caption"`
	CommentsCount    *int64 `json:"comments_count"`
	LikeCount        *int64 `json:"like_count"`
	ViewCount        *int64 `json:"view_count"`
	MediaType        string `json:"media_type"`
	MediaProductType string `json:"media_product_type"`
	MediaURL         string `json:"media_url"`
	Permalink        string `json:"permalink"`
	ThumbnailURL     string `json:"thumbnail_url"`
	Timestamp        string `json:"timestamp"`
	Username         string `json:"username"`
}

type mediaPage struct {
	Data   []media `json:"data"`
	Paging struct {
		Cursors struct {
			After string `json:"after"`
		} `json:"cursors"`
		Next string `json:"next"`
	} `json:"paging"`
}

func mediaItem(m media, author, via, query, source string, payloadIdx int) model.FetchedItem {
	metrics := map[string]any{}
	if m.MediaType != "" {
		metrics["media_type"] = m.MediaType
	}
	if m.MediaProductType != "" {
		metrics["media_product_type"] = m.MediaProductType
	}
	if m.LikeCount != nil {
		metrics["likes"] = *m.LikeCount
	}
	if m.CommentsCount != nil {
		metrics["comments"] = *m.CommentsCount
	}
	if m.ViewCount != nil {
		metrics["views"] = *m.ViewCount
	}
	if m.Username != "" {
		author = m.Username
	}
	it := model.FetchedItem{
		Platform: model.Instagram, ExternalID: m.ID, Kind: model.ItemPost, URL: m.Permalink,
		Body: m.Caption, BodyFormat: model.FormatText, AuthorHandle: author, Metrics: metrics,
		DiscoveredVia: via, Query: query, SourceURL: source, PayloadIndex: payloadIdx,
	}
	if t := parseTime(m.Timestamp); !t.IsZero() {
		it.PublishedAt = &t
	}
	switch {
	case m.MediaType == "VIDEO" && m.ThumbnailURL != "":
		it.Images = []string{m.ThumbnailURL}
	case m.MediaURL != "" && m.MediaType != "VIDEO":
		it.Images = []string{m.MediaURL}
	case m.ThumbnailURL != "":
		it.Images = []string{m.ThumbnailURL}
	}
	return it
}
