package arcticshift

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
)

// ErrCountUnsupported means Arctic Shift could not answer a count query
// (it times out keyword search on very active subreddits).
var ErrCountUnsupported = errors.New("arctic shift could not count this query")

// Count returns how many posts ("posts": title and selftext) or comments
// ("comments": body) in subreddit since after match a keyword search, using
// the aggregate endpoints (one request). It goes through the same gate as
// collection (spacing, per-minute and daily caps, 429 handling), but a
// query timeout is reported as ErrCountUnsupported instead of a platform
// failure, so probing never opens the breaker.
//
// keyword is Arctic Shift full-text syntax: quoted phrases and OR work
// ("meghana foods" OR meghanas). before may be zero.
func (c *Client) Count(ctx context.Context, kind, subreddit, keyword string, after, before time.Time) (int, error) {
	params := url.Values{"subreddit": {subreddit}, "aggregate": {"subreddit"}, "after": {after.UTC().Format("2006-01-02")}}
	if !before.IsZero() {
		params.Set("before", before.UTC().Format("2006-01-02"))
	}
	var path string
	switch kind {
	case "posts":
		path = "/api/posts/search/aggregate"
		params.Set("query", keyword)
	case "comments":
		path = "/api/comments/search/aggregate"
		params.Set("body", keyword)
	default:
		return 0, fmt.Errorf("count: unknown kind %q", kind)
	}
	body, err := c.once(ctx, path, params)
	if err != nil {
		return 0, err
	}
	return parseAggregateCount(body)
}

// SubredditExists asks /api/subreddits/search whether Arctic Shift knows the
// subreddit (its list is updated infrequently, so false means "not archived").
func (c *Client) SubredditExists(ctx context.Context, name string) (bool, error) {
	body, err := c.once(ctx, "/api/subreddits/search", url.Values{"subreddit": {name}, "limit": {"1"}})
	if err != nil {
		return false, err
	}
	var env struct {
		Data []struct {
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return false, fmt.Errorf("subreddits/search: %w", err)
	}
	for _, d := range env.Data {
		if strings.EqualFold(d.DisplayName, name) {
			return true, nil
		}
	}
	return false, nil
}

// once sends one gated request and returns the body of a 200 answer.
func (c *Client) once(ctx context.Context, path string, params url.Values) ([]byte, error) {
	for attempt := 0; attempt < 3; attempt++ {
		if err := c.gate.Acquire(ctx); err != nil {
			return nil, err
		}
		if err := c.gate.Spend(ctx, db.MetricRequests, 1, int64(c.cfg.DailyCap)); err != nil {
			return nil, err
		}
		resp, err := connectors.Get(ctx, c.http, c.base+path+"?"+params.Encode(), c.clock.Now())
		if err != nil {
			return nil, err
		}
		switch {
		case resp.Status == http.StatusTooManyRequests:
			d, ok := connectors.RetryAfter(resp.Header, c.clock.Now())
			if err := c.gate.RateLimited(ctx, d, ok); err != nil {
				return nil, err
			}
			continue
		case isTimeoutBody(resp.Body):
			return nil, ErrCountUnsupported
		case resp.Status != http.StatusOK:
			return nil, fmt.Errorf("arctic shift %s: HTTP %d: %s", path, resp.Status, snippet(resp.Body))
		}
		var env struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(resp.Body, &env) == nil {
			if msg := errorText(env.Error); msg != "" {
				if isTimeoutBody([]byte(msg)) {
					return nil, ErrCountUnsupported
				}
				return nil, fmt.Errorf("arctic shift %s: %s", path, msg)
			}
		}
		if err := c.gate.Success(ctx); err != nil {
			return nil, err
		}
		return resp.Body, nil
	}
	return nil, fmt.Errorf("arctic shift %s: still rate limited", path)
}

// parseAggregateCount sums the bucket counts of an aggregate answer. Arctic
// Shift sends the count as a string ({"data":[{"key":"bangalore","count":"23"}]});
// numbers and doc_count are accepted too.
func parseAggregateCount(body []byte) (int, error) {
	var env struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return 0, fmt.Errorf("aggregate: %w", err)
	}
	total := 0
	for _, b := range env.Data {
		for _, k := range []string{"doc_count", "count"} {
			if raw, ok := b[k]; ok {
				n, err := countValue(raw)
				if err != nil {
					return 0, fmt.Errorf("aggregate %s: %w", k, err)
				}
				total += n
				break
			}
		}
	}
	return total, nil
}

// countValue reads 23 or "23".
func countValue(raw json.RawMessage) (int, error) {
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("count %s is neither a number nor a string", raw)
	}
	return strconv.Atoi(strings.TrimSpace(s))
}
