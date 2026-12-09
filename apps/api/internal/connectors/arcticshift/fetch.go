package arcticshift

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/model"
)

// Fetch pages a subreddit's posts in ascending created_utc order:
//
//	after = date_from, else watermark - overlap, else now - initial lookback
//
// and each next page starts one second before the last post seen (dedupe by
// id), so a page boundary never drops posts that share a second. Because the
// feed is ascending, every post between `after` and the newest post kept has
// been fetched, so the new watermark is simply the newest post kept: a budget
// stop (pages or items) leaves no gap, and the next run continues from there
// (minus the 1h overlap). A run whose date_from is newer than the watermark
// does not move the watermark.
func (c *Client) Fetch(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	b = b.Normalized()
	log := b.Logger()
	res := model.FetchResult{Next: cur}
	res.Next.TargetID = t.ID
	if t.Kind != model.KindSubreddit {
		return res, connectors.Permanent(fmt.Errorf("arcticshift: unsupported target kind %q", t.Kind))
	}
	sub := NormalizeSubreddit(t.Value)
	if sub == "" {
		return res, connectors.Permanent(fmt.Errorf("arcticshift: empty subreddit"))
	}
	now := c.clock.Now()
	var wm *time.Time
	if cur.WatermarkTS != nil {
		w := cur.WatermarkTS.Add(-c.overlap)
		wm = &w
	}
	start, advance := now.Add(-c.lookback), true
	switch {
	case b.DateFrom != nil:
		start = *b.DateFrom
		advance = wm == nil || !start.After(*wm)
	case wm != nil:
		start = *wm
	}

	source := c.base + "/api/posts/search?subreddit=" + url.QueryEscape(sub)
	limit := c.cfg.PageLimit
	after := start.Unix()
	seen := map[string]bool{}
	var newest time.Time
	var newestID string
	for res.Pages < b.MaxPages {
		params := url.Values{
			"subreddit": {sub},
			"after":     {strconv.FormatInt(after, 10)},
			"sort":      {"asc"},
			"fields":    {PostFields},
		}
		data, payload, err := c.call(ctx, "/api/posts/search", params, &limit, &res, log)
		if err != nil {
			return res, err
		}
		res.Pages++
		var posts []post
		if err := json.Unmarshal(data, &posts); err != nil {
			return res, fmt.Errorf("arcticshift: decode posts: %w", err)
		}
		res.Payloads = append(res.Payloads, payload)
		idx := len(res.Payloads) - 1
		fresh, full := 0, false
		for _, p := range posts {
			if p.ID == "" || seen[p.ID] {
				continue
			}
			if len(res.Items) >= b.MaxItems {
				full = true
				break
			}
			seen[p.ID] = true
			fresh++
			res.Items = append(res.Items, c.postItem(p, model.ViaRedditListing, source, idx, payload.FetchedAt))
			if ct := p.CreatedUTC.Time; !ct.Before(newest) {
				newest, newestID = ct, fullname("t3_", p.ID)
			}
		}
		log.Info("arctic shift page", "subreddit", sub, "page", res.Pages, "posts", len(posts), "new", fresh,
			"limit", limit, "after", after)
		if full {
			break
		}
		if len(posts) < limit {
			res.Done = true
			break
		}
		if fresh == 0 {
			// A full page of already-seen posts (more than `limit` posts in one
			// second, or the API ignored `after`): stop instead of looping.
			log.Warn("arctic shift page had no new posts; stopping", "subreddit", sub, "after", after)
			break
		}
		after = newest.Unix() - 1
	}
	if advance && !newest.IsZero() && (cur.WatermarkTS == nil || newest.After(*cur.WatermarkTS)) {
		n := newest
		res.Next.WatermarkTS, res.Next.WatermarkID = &n, newestID
	}
	return res, nil
}

// CommentTree fetches a post's comment tree (/api/comments/tree). Every
// comment becomes an item with parent = the post; the reply parent and depth
// go into metrics. Collapsed "more" nodes are counted, not followed.
func (c *Client) CommentTree(ctx context.Context, postID, subreddit string, log *slog.Logger) (model.FetchResult, error) {
	if log == nil {
		log = c.log
	}
	var res model.FetchResult
	link := fullname("t3_", postID)
	sub := NormalizeSubreddit(subreddit)
	source := c.base + "/api/comments/tree?link_id=" + link
	limit := TreeLimit
	data, payload, err := c.call(ctx, "/api/comments/tree", url.Values{"link_id": {link}}, &limit, &res, log)
	if err != nil {
		return res, err
	}
	res.Pages = 1
	res.Payloads = append(res.Payloads, payload)
	var flat []treeComment
	more := 0
	if err := walkTree(data, 0, &flat, &more); err != nil {
		return res, fmt.Errorf("arcticshift: decode comment tree: %w", err)
	}
	seen := map[string]bool{}
	for _, tc := range flat {
		if tc.c.ID == "" || seen[tc.c.ID] {
			continue
		}
		seen[tc.c.ID] = true
		res.Items = append(res.Items, c.commentItem(tc.c, link, sub, tc.depth, model.ViaRedditCommentTree, source, 0))
	}
	res.Done = true
	log.Info("arctic shift comment tree", "post", link, "comments", len(res.Items), "collapsed_more", more, "limit", limit)
	return res, nil
}

// PostsByIDs re-fetches posts by fullname (/api/posts/ids), IDsPerRequest
// per request, for the 48h final-score re-fetch.
func (c *Client) PostsByIDs(ctx context.Context, fullnames []string, log *slog.Logger) (model.FetchResult, error) {
	if log == nil {
		log = c.log
	}
	var res model.FetchResult
	source := c.base + "/api/posts/ids"
	for start := 0; start < len(fullnames); start += IDsPerRequest {
		batch := fullnames[start:min(len(fullnames), start+IDsPerRequest)]
		ids := make([]string, len(batch))
		for i, f := range batch {
			ids[i] = bareID(f)
		}
		params := url.Values{"ids": {strings.Join(ids, ",")}, "fields": {PostFields}}
		data, payload, err := c.call(ctx, "/api/posts/ids", params, nil, &res, log)
		if err != nil {
			return res, err
		}
		res.Pages++
		var posts []post
		if err := json.Unmarshal(data, &posts); err != nil {
			return res, fmt.Errorf("arcticshift: decode posts by id: %w", err)
		}
		res.Payloads = append(res.Payloads, payload)
		idx := len(res.Payloads) - 1
		for _, p := range posts {
			if p.ID == "" {
				continue
			}
			it := c.postItem(p, model.ViaRedditListing, source, idx, payload.FetchedAt)
			it.Metrics["final_at"] = payload.FetchedAt.UTC().Format(time.RFC3339)
			res.Items = append(res.Items, it)
		}
	}
	res.Done = true
	return res, nil
}

// SearchComments reads one page of /api/comments/search for a subreddit
// (ascending from after). Collection uses comment trees for food posts; this
// is kept for targeted reads and the smoke test.
func (c *Client) SearchComments(ctx context.Context, subreddit string, after time.Time, log *slog.Logger) (model.FetchResult, error) {
	if log == nil {
		log = c.log
	}
	var res model.FetchResult
	sub := NormalizeSubreddit(subreddit)
	source := c.base + "/api/comments/search?subreddit=" + url.QueryEscape(sub)
	limit := c.cfg.PageLimit
	params := url.Values{
		"subreddit": {sub}, "after": {strconv.FormatInt(after.Unix(), 10)}, "sort": {"asc"}, "fields": {CommentFields},
	}
	data, payload, err := c.call(ctx, "/api/comments/search", params, &limit, &res, log)
	if err != nil {
		return res, err
	}
	res.Pages = 1
	var cms []comment
	if err := json.Unmarshal(data, &cms); err != nil {
		return res, fmt.Errorf("arcticshift: decode comments: %w", err)
	}
	res.Payloads = append(res.Payloads, payload)
	for _, cm := range cms {
		if cm.ID == "" {
			continue
		}
		res.Items = append(res.Items, c.commentItem(cm, "", sub, 0, model.ViaRedditListing, source, 0))
	}
	res.Done = len(cms) < limit
	return res, nil
}

type treeComment struct {
	c     comment
	depth int
}

// walkTree accepts the shapes a comment tree may take: an array of nodes, a
// Listing object {"kind":"Listing","data":{"children":[...]}}, nodes wrapped
// as {"kind":"t1","data":{...}} or bare comment objects, and "" for no
// replies. Nodes of kind "more" are collapsed comments.
func walkTree(raw json.RawMessage, depth int, out *[]treeComment, more *int) error {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == `""` {
		return nil
	}
	switch s[0] {
	case '[':
		var nodes []json.RawMessage
		if err := json.Unmarshal(raw, &nodes); err != nil {
			return err
		}
		for _, n := range nodes {
			if err := walkNode(n, depth, out, more); err != nil {
				return err
			}
		}
		return nil
	case '{':
		var listing struct {
			Kind string `json:"kind"`
			Data struct {
				Children json.RawMessage `json:"children"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &listing); err == nil && strings.EqualFold(listing.Kind, "Listing") {
			return walkTree(listing.Data.Children, depth, out, more)
		}
		return walkNode(raw, depth, out, more)
	}
	return nil
}

func walkNode(raw json.RawMessage, depth int, out *[]treeComment, more *int) error {
	var wrap struct {
		Kind string          `json:"kind"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return err
	}
	body := raw
	if wrap.Kind == "more" {
		var m struct {
			Children []string `json:"children"`
			Count    int      `json:"count"`
		}
		if len(wrap.Data) > 0 {
			_ = json.Unmarshal(wrap.Data, &m)
		} else {
			_ = json.Unmarshal(raw, &m)
		}
		*more += max(m.Count, len(m.Children))
		return nil
	}
	if wrap.Kind != "" && len(wrap.Data) > 0 && wrap.Data[0] == '{' {
		body = wrap.Data
	}
	var cm comment
	if err := json.Unmarshal(body, &cm); err != nil {
		return err
	}
	*out = append(*out, treeComment{c: cm, depth: depth})
	return walkTree(cm.Replies, depth+1, out, more)
}
