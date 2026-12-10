package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/model"
)

// Fetch dispatches on the target kind.
func (c *Client) Fetch(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	b = b.Normalized()
	switch t.Kind {
	case model.KindIGAccount:
		return c.fetchAccount(ctx, t, cur, b)
	case model.KindHashtag:
		if !c.cfg.HashtagsEnabled {
			return model.FetchResult{Next: cur}, &connectors.SkipError{
				Reason: "instagram hashtag targets are disabled (instagram.hashtags_enabled=false; hashtag search needs Meta App Review)"}
		}
		return c.fetchHashtag(ctx, t, cur, b)
	default:
		return model.FetchResult{Next: cur}, connectors.Permanent(fmt.Errorf("instagram: unsupported target kind %q", t.Kind))
	}
}

func (c *Client) pagerConfig(search bool) connectors.PagerConfig {
	return connectors.PagerConfig{
		Overlap: c.inc.Overlap.Duration, InitialLookback: c.inc.InitialLookback.Duration, Now: c.clock.Now(),
		Search: search, MinNewRatio: c.inc.SearchMinNewRatio, LowPages: c.inc.SearchLowPages,
	}
}

// fetchAccount reads an account's media newest first through Business
// Discovery, stopping at the watermark minus the overlap.
func (c *Client) fetchAccount(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	log := b.Logger()
	res := model.FetchResult{Next: cur}
	user := strings.TrimPrefix(strings.TrimSpace(t.Value), "@")
	if !usernameRe.MatchString(user) {
		return res, connectors.Permanent(fmt.Errorf("instagram: invalid username %q", t.Value))
	}
	source := c.base + "/" + c.version + "/" + c.account + "?fields=" +
		url.QueryEscape("business_discovery.username("+user+"){media}")
	pager := connectors.NewDescPager(cur, b, c.pagerConfig(false))
	token := pager.StartToken()
	if token != "" && !cursorRe.MatchString(token) {
		pager.DropToken()
		token = ""
	}
	for {
		size := pager.PageSize(c.cfg.MediaLimit)
		edge := fmt.Sprintf("media.limit(%d)", size)
		if token != "" {
			edge = fmt.Sprintf("media.after(%s).limit(%d)", token, size)
		}
		fields := fmt.Sprintf("business_discovery.username(%s){id,username,followers_count,media_count,%s{%s}}", user, edge, MediaFields)
		resp, err := c.call(ctx, "/"+c.account, url.Values{"fields": {fields}}, &res, log)
		if err != nil {
			return res, err
		}
		res.Pages++
		res.Payloads = append(res.Payloads, payloadOf(resp))
		idx := len(res.Payloads) - 1
		var body struct {
			BusinessDiscovery struct {
				Username string    `json:"username"`
				Media    mediaPage `json:"media"`
			} `json:"business_discovery"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return res, fmt.Errorf("instagram: decode business_discovery: %w", err)
		}
		page := body.BusinessDiscovery.Media
		next := page.Paging.Cursors.After
		if len(page.Data) < size || !cursorRe.MatchString(next) {
			next = ""
		}
		entries := make([]connectors.Entry, len(page.Data))
		for i, m := range page.Data {
			entries[i] = connectors.Entry{ID: m.ID, At: parseTime(m.Timestamp)}
		}
		keep, cont, err := pager.Page(ctx, token, entries, next)
		if err != nil {
			return res, err
		}
		for _, i := range keep {
			res.Items = append(res.Items, mediaItem(page.Data[i], user, model.ViaIGAccount, strings.ToLower(user), source, idx))
		}
		log.Info("instagram media page", "account", user, "page", res.Pages, "media", len(page.Data), "kept", len(keep))
		if !cont {
			break
		}
		token = next
	}
	res.Done = pager.Done()
	res.Next = pager.Next()
	res.Next.TargetID = t.ID
	return res, nil
}

// fetchHashtag reads recent media for a hashtag (last 24h, not strictly
// chronological), so it is treated as a search feed: stop after LowPages
// pages with under MinNewRatio new items, or at the page budget.
func (c *Client) fetchHashtag(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	log := b.Logger()
	res := model.FetchResult{Next: cur}
	tag := strings.TrimPrefix(strings.TrimSpace(t.Value), "#")
	if !hashtagRe.MatchString(tag) {
		return res, connectors.Permanent(fmt.Errorf("instagram: invalid hashtag %q", t.Value))
	}
	hid, err := c.hashtagID(ctx, tag, &res, log)
	if err != nil {
		return res, err
	}
	source := c.base + "/" + c.version + "/" + hid + "/recent_media?user_id=" + url.QueryEscape(c.account)
	pager := connectors.NewDescPager(cur, b, c.pagerConfig(true))
	token := pager.StartToken()
	for {
		size := pager.PageSize(hashtagPageMax)
		params := url.Values{"user_id": {c.account}, "fields": {HashtagMediaFields}, "limit": {strconv.Itoa(size)}}
		if token != "" {
			params.Set("after", token)
		}
		resp, err := c.call(ctx, "/"+hid+"/recent_media", params, &res, log)
		if err != nil {
			return res, err
		}
		res.Pages++
		res.Payloads = append(res.Payloads, payloadOf(resp))
		idx := len(res.Payloads) - 1
		var page mediaPage
		if err := json.Unmarshal(resp.Body, &page); err != nil {
			return res, fmt.Errorf("instagram: decode recent_media: %w", err)
		}
		next := page.Paging.Cursors.After
		if page.Paging.Next == "" || len(page.Data) == 0 {
			next = ""
		}
		entries := make([]connectors.Entry, len(page.Data))
		for i, m := range page.Data {
			entries[i] = connectors.Entry{ID: m.ID, At: parseTime(m.Timestamp)}
		}
		keep, cont, err := pager.Page(ctx, token, entries, next)
		if err != nil {
			return res, err
		}
		for _, i := range keep {
			res.Items = append(res.Items, mediaItem(page.Data[i], "", model.ViaIGHashtag, strings.ToLower(tag), source, idx))
		}
		if !cont {
			break
		}
		token = next
	}
	res.Done = pager.Done()
	res.Next = pager.Next()
	res.Next.TargetID = t.ID
	return res, nil
}

func (c *Client) hashtagID(ctx context.Context, tag string, res *model.FetchResult, log *slog.Logger) (string, error) {
	c.mu.Lock()
	if id, ok := c.hashtags[strings.ToLower(tag)]; ok {
		c.mu.Unlock()
		return id, nil
	}
	c.mu.Unlock()
	resp, err := c.call(ctx, "/ig_hashtag_search", url.Values{"user_id": {c.account}, "q": {tag}}, res, log)
	if err != nil {
		return "", err
	}
	res.Payloads = append(res.Payloads, payloadOf(resp))
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil || len(body.Data) == 0 || body.Data[0].ID == "" {
		return "", connectors.Permanent(fmt.Errorf("instagram: hashtag %q not found", tag))
	}
	id := body.Data[0].ID
	c.mu.Lock()
	c.hashtags[strings.ToLower(tag)] = id
	c.mu.Unlock()
	return id, nil
}
