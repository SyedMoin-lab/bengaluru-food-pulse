package arcticshift

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Post is one archived Reddit post as Arctic Shift returns it.
type Post struct {
	ID          string
	Author      string
	Created     time.Time
	Subreddit   string
	Title       string
	Selftext    string
	Score       int64
	NumComments int64
}

// SearchPosts runs a full-text search (title and selftext) in one subreddit
// since after, newest first, one page of at most limit posts. query uses
// Arctic Shift syntax: quoted phrases and OR work. It goes through the same
// gate as collection; a query Arctic Shift cannot answer in time returns
// ErrCountUnsupported.
func (c *Client) SearchPosts(ctx context.Context, subreddit, query string, after time.Time, limit int) ([]Post, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	params := url.Values{
		"subreddit": {subreddit}, "query": {query}, "after": {after.UTC().Format("2006-01-02")},
		"limit": {strconv.Itoa(limit)}, "sort": {"desc"},
	}
	body, err := c.once(ctx, "/api/posts/search", params)
	if err != nil {
		return nil, err
	}
	return decodePosts(body)
}

// ListPosts returns one page of a subreddit's posts created before before,
// newest first (no keyword search: Arctic Shift's full-text search often
// times out, the plain listing does not).
func (c *Client) ListPosts(ctx context.Context, subreddit string, after, before time.Time, limit int) ([]Post, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	params := url.Values{
		"subreddit": {subreddit}, "after": {strconv.FormatInt(after.Unix(), 10)},
		"before": {strconv.FormatInt(before.Unix(), 10)}, "limit": {strconv.Itoa(limit)}, "sort": {"desc"},
		"fields": {"id,author,created_utc,subreddit,title,selftext,score,num_comments"},
	}
	body, err := c.once(ctx, "/api/posts/search", params)
	if err != nil {
		return nil, err
	}
	return decodePosts(body)
}

func decodePosts(body []byte) ([]Post, error) {
	var env struct {
		Data []post `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("posts/search: %w", err)
	}
	out := make([]Post, 0, len(env.Data))
	for _, p := range env.Data {
		if p.ID == "" {
			continue
		}
		q := Post{ID: bareID(p.ID), Author: p.Author, Created: p.CreatedUTC.Time, Subreddit: p.Subreddit,
			Title: p.Title, Selftext: p.Selftext}
		if p.Score != nil {
			q.Score = *p.Score
		}
		if p.NumComments != nil {
			q.NumComments = *p.NumComments
		}
		out = append(out, q)
	}
	return out, nil
}
