package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/model"
)

// Fetch dispatches on the target kind.
func (c *Client) Fetch(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	b = b.Normalized()
	switch t.Kind {
	case model.KindIGAccount:
		return c.fetchAccount(ctx, t, cur, b)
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
