package youtube

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/model"
)

// JSON shapes (fields verified against the resource references on
// developers.google.com/youtube/v3/docs, 2026-12-09).
type thumbnails map[string]struct {
	URL string `json:"url"`
}

type videoResource struct {
	ID      string `json:"id"`
	Snippet struct {
		PublishedAt  string     `json:"publishedAt"`
		ChannelID    string     `json:"channelId"`
		Title        string     `json:"title"`
		Description  string     `json:"description"`
		ChannelTitle string     `json:"channelTitle"`
		Tags         []string   `json:"tags"`
		Thumbnails   thumbnails `json:"thumbnails"`
	} `json:"snippet"`
	Statistics struct {
		ViewCount    string `json:"viewCount"`
		LikeCount    string `json:"likeCount"`
		CommentCount string `json:"commentCount"`
	} `json:"statistics"`
	ContentDetails struct {
		Duration string `json:"duration"`
	} `json:"contentDetails"`
}

type commentResource struct {
	ID      string `json:"id"`
	Snippet struct {
		VideoID           string `json:"videoId"`
		AuthorDisplayName string `json:"authorDisplayName"`
		AuthorChannelID   struct {
			Value string `json:"value"`
		} `json:"authorChannelId"`
		TextDisplay  string `json:"textDisplay"`
		TextOriginal string `json:"textOriginal"`
		ParentID     string `json:"parentId"`
		LikeCount    int64  `json:"likeCount"`
		PublishedAt  string `json:"publishedAt"`
		UpdatedAt    string `json:"updatedAt"`
	} `json:"snippet"`
}

// Fetch dispatches on the target kind.
func (c *Client) Fetch(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	b = b.Normalized()
	switch t.Kind {
	case model.KindChannel:
		return c.fetchChannel(ctx, t, cur, b)
	case model.KindQuery:
		return c.fetchQuery(ctx, t, cur, b)
	default:
		return model.FetchResult{Next: cur}, connectors.Permanent(fmt.Errorf("youtube: unsupported target kind %q", t.Kind))
	}
}

func (c *Client) pagerConfig(search bool) connectors.PagerConfig {
	return connectors.PagerConfig{
		Overlap: c.inc.Overlap.Duration, InitialLookback: c.inc.InitialLookback.Duration, Now: c.clock.Now(),
		Search: search, MinNewRatio: c.inc.SearchMinNewRatio, LowPages: c.inc.SearchLowPages,
	}
}

// uploadsPlaylist resolves a channel id (UC...) or handle (@name) to its
// uploads playlist via channels.list (cached per process).
func (c *Client) uploadsPlaylist(ctx context.Context, channel string, res *model.FetchResult, log *slog.Logger) (string, error) {
	c.mu.Lock()
	if id, ok := c.uploads[channel]; ok {
		c.mu.Unlock()
		return id, nil
	}
	c.mu.Unlock()
	params := url.Values{"part": {"contentDetails"}}
	if strings.HasPrefix(channel, "@") {
		params.Set("forHandle", channel)
	} else {
		params.Set("id", channel)
	}
	resp, err := c.call(ctx, "/channels", params, false, res, log)
	if err != nil {
		return "", permanentIfAPI(err)
	}
	res.Payloads = append(res.Payloads, payloadOf(resp))
	var body struct {
		Items []struct {
			ContentDetails struct {
				RelatedPlaylists struct {
					Uploads string `json:"uploads"`
				} `json:"relatedPlaylists"`
			} `json:"contentDetails"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return "", fmt.Errorf("youtube: decode channels: %w", err)
	}
	if len(body.Items) == 0 || body.Items[0].ContentDetails.RelatedPlaylists.Uploads == "" {
		return "", connectors.Permanent(fmt.Errorf("youtube: channel %q not found", channel))
	}
	id := body.Items[0].ContentDetails.RelatedPlaylists.Uploads
	c.mu.Lock()
	c.uploads[channel] = id
	c.mu.Unlock()
	return id, nil
}

// fetchChannel walks the uploads playlist newest first until the watermark
// (minus the overlap), the budget, or the end.
func (c *Client) fetchChannel(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	log := b.Logger()
	res := model.FetchResult{Next: cur}
	uploads, err := c.uploadsPlaylist(ctx, strings.TrimSpace(t.Value), &res, log)
	if err != nil {
		return res, err
	}
	pager := connectors.NewDescPager(cur, b, c.pagerConfig(false))
	token := pager.StartToken()
	retried := false
	var ids []string
	for {
		params := url.Values{"part": {"contentDetails,snippet"}, "playlistId": {uploads},
			"maxResults": {strconv.Itoa(pager.PageSize(maxPerPage))}}
		if token != "" {
			params.Set("pageToken", token)
		}
		resp, err := c.call(ctx, "/playlistItems", params, false, &res, log)
		if err != nil {
			if token != "" && !retried && isAPIError(err, 400) {
				log.Warn("youtube page token rejected; restarting sweep from newest", "err", err)
				pager.DropToken()
				token, retried = "", true
				continue
			}
			return res, permanentIfAPI(err)
		}
		res.Pages++
		res.Payloads = append(res.Payloads, payloadOf(resp))
		var page struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				Snippet struct {
					PublishedAt string `json:"publishedAt"`
				} `json:"snippet"`
				ContentDetails struct {
					VideoID          string `json:"videoId"`
					VideoPublishedAt string `json:"videoPublishedAt"`
				} `json:"contentDetails"`
			} `json:"items"`
		}
		if err := json.Unmarshal(resp.Body, &page); err != nil {
			return res, fmt.Errorf("youtube: decode playlistItems: %w", err)
		}
		var entries []connectors.Entry
		for _, it := range page.Items {
			if it.ContentDetails.VideoID == "" {
				continue
			}
			at := parseTime(it.ContentDetails.VideoPublishedAt)
			if at.IsZero() {
				at = parseTime(it.Snippet.PublishedAt)
			}
			entries = append(entries, connectors.Entry{ID: it.ContentDetails.VideoID, At: at})
		}
		keep, cont, err := pager.Page(ctx, token, entries, page.NextPageToken)
		if err != nil {
			return res, err
		}
		for _, i := range keep {
			ids = append(ids, entries[i].ID)
		}
		log.Info("youtube playlist page", "page", res.Pages, "entries", len(entries), "kept", len(keep))
		if !cont {
			break
		}
		token = page.NextPageToken
	}
	source := connectors.CanonicalSourceURL(c.base + "/playlistItems?part=contentDetails,snippet&playlistId=" + url.QueryEscape(uploads))
	if err := c.details(ctx, ids, model.ViaYTChannelPlaylist, t.Value, source, b, &res, log); err != nil {
		return res, err
	}
	res.Done = pager.Done()
	res.Next = pager.Next()
	res.Next.TargetID = t.ID
	return res, nil
}

// fetchQuery runs search.list ordered by date with publishedAfter = floor
// (watermark - overlap). It stops after the search-feed rule: LowPages pages
// with under MinNewRatio new items, or the page budget.
func (c *Client) fetchQuery(ctx context.Context, t model.Target, cur model.Cursor, b connectors.Budget) (model.FetchResult, error) {
	log := b.Logger()
	res := model.FetchResult{Next: cur}
	pager := connectors.NewDescPager(cur, b, c.pagerConfig(true))
	token := pager.StartToken()
	q := strings.TrimSpace(t.Value)
	retried := false
	var ids []string
	for {
		params := url.Values{"part": {"snippet"}, "type": {"video"}, "q": {q}, "order": {"date"},
			"publishedAfter": {pager.Floor().UTC().Format(time.RFC3339)}, "regionCode": {regionCode},
			"maxResults": {strconv.Itoa(pager.PageSize(maxPerPage))}}
		if token != "" {
			params.Set("pageToken", token)
		}
		resp, err := c.call(ctx, "/search", params, true, &res, log)
		if err != nil {
			if token != "" && !retried && isAPIError(err, 400) {
				log.Warn("youtube search page token rejected; restarting sweep", "err", err)
				pager.DropToken()
				token, retried = "", true
				continue
			}
			return res, permanentIfAPI(err)
		}
		res.Pages++
		res.Payloads = append(res.Payloads, payloadOf(resp))
		var page struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				ID struct {
					VideoID string `json:"videoId"`
				} `json:"id"`
				Snippet struct {
					PublishedAt string `json:"publishedAt"`
				} `json:"snippet"`
			} `json:"items"`
		}
		if err := json.Unmarshal(resp.Body, &page); err != nil {
			return res, fmt.Errorf("youtube: decode search: %w", err)
		}
		var entries []connectors.Entry
		for _, it := range page.Items {
			if it.ID.VideoID != "" {
				entries = append(entries, connectors.Entry{ID: it.ID.VideoID, At: parseTime(it.Snippet.PublishedAt)})
			}
		}
		keep, cont, err := pager.Page(ctx, token, entries, page.NextPageToken)
		if err != nil {
			return res, err
		}
		for _, i := range keep {
			ids = append(ids, entries[i].ID)
		}
		log.Info("youtube search page", "page", res.Pages, "entries", len(entries), "kept", len(keep))
		if !cont {
			break
		}
		token = page.NextPageToken
	}
	source := connectors.CanonicalSourceURL(c.base + "/search?part=snippet&type=video&order=date&regionCode=" + regionCode + "&q=" + url.QueryEscape(q))
	if err := c.details(ctx, ids, model.ViaYTSearch, q, source, b, &res, log); err != nil {
		return res, err
	}
	res.Done = pager.Done()
	res.Next = pager.Next()
	res.Next.TargetID = t.ID
	return res, nil
}

// details loads videos.list in batches of 50 and, for videos new to us,
// commentThreads.list up to CommentPagesPerVideo pages each.
func (c *Client) details(ctx context.Context, plain []string, via, query, source string, b connectors.Budget, res *model.FetchResult, log *slog.Logger) error {
	if len(plain) == 0 {
		return nil
	}
	videos, err := c.videos(ctx, plain, res, log)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	if b.Known != nil {
		if known, err = b.Known(ctx, plain); err != nil {
			return err
		}
	}
	for _, v := range videos {
		it := v.item
		it.DiscoveredVia, it.Query, it.SourceURL = via, query, source
		res.Items = append(res.Items, it)
	}
	for _, v := range videos {
		if known[v.item.ExternalID] || c.cfg.CommentPagesPerVideo == 0 {
			continue
		}
		if n, ok := parseCount(v.commentCount); ok && n == 0 {
			continue
		}
		if err := c.comments(ctx, v.item.ExternalID, via, query, res, log); err != nil {
			return err
		}
	}
	return nil
}

type videoOut struct {
	item         model.FetchedItem
	commentCount string
}

func (c *Client) videos(ctx context.Context, ids []string, res *model.FetchResult, log *slog.Logger) ([]videoOut, error) {
	var out []videoOut
	for start := 0; start < len(ids); start += idsPerCall {
		batch := ids[start:min(len(ids), start+idsPerCall)]
		params := url.Values{"part": {"snippet,statistics,contentDetails"}, "id": {strings.Join(batch, ",")}}
		resp, err := c.call(ctx, "/videos", params, false, res, log)
		if err != nil {
			return out, permanentIfAPI(err)
		}
		res.Payloads = append(res.Payloads, payloadOf(resp))
		idx := len(res.Payloads) - 1
		var body struct {
			Items []videoResource `json:"items"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return out, fmt.Errorf("youtube: decode videos: %w", err)
		}
		for _, v := range body.Items {
			out = append(out, videoOut{item: videoItem(v, idx), commentCount: v.Statistics.CommentCount})
		}
	}
	return out, nil
}

func videoItem(v videoResource, payloadIdx int) model.FetchedItem {
	// The channel (the video's author) is kept only as the hashed author_hash.
	m := map[string]any{}
	if n, ok := parseCount(v.Statistics.ViewCount); ok {
		m["views"] = n
	}
	if n, ok := parseCount(v.Statistics.LikeCount); ok {
		m["likes"] = n
	}
	if n, ok := parseCount(v.Statistics.CommentCount); ok {
		m["comments"] = n
	}
	if v.ContentDetails.Duration != "" {
		m["duration"] = v.ContentDetails.Duration
	}
	if len(v.Snippet.Tags) > 0 {
		m["tags"] = v.Snippet.Tags
	}
	it := model.FetchedItem{
		Platform: model.YouTube, ExternalID: v.ID, Kind: model.ItemVideo,
		URL: "https://www.youtube.com/watch?v=" + v.ID, Title: v.Snippet.Title, Body: v.Snippet.Description,
		BodyFormat: model.FormatText, AuthorHandle: v.Snippet.ChannelID, Metrics: m, PayloadIndex: payloadIdx,
	}
	if t := parseTime(v.Snippet.PublishedAt); !t.IsZero() {
		it.PublishedAt = &t
	}
	for _, k := range []string{"high", "medium", "default"} {
		if th, ok := v.Snippet.Thumbnails[k]; ok && th.URL != "" {
			it.Images = []string{th.URL}
			break
		}
	}
	return it
}

func commentItem(cr commentResource, videoID string, payloadIdx int) model.FetchedItem {
	text := cr.Snippet.TextOriginal
	if text == "" {
		text = cr.Snippet.TextDisplay
	}
	author := cr.Snippet.AuthorChannelID.Value
	if author == "" {
		author = cr.Snippet.AuthorDisplayName
	}
	m := map[string]any{"likes": cr.Snippet.LikeCount}
	if cr.Snippet.ParentID != "" {
		m["parent_comment_id"] = cr.Snippet.ParentID
	}
	it := model.FetchedItem{
		Platform: model.YouTube, ExternalID: cr.ID, Kind: model.ItemComment, ParentExternalID: videoID,
		Body: text, BodyFormat: model.FormatText, AuthorHandle: author, Metrics: m, PayloadIndex: payloadIdx,
	}
	if videoID != "" {
		it.URL = "https://www.youtube.com/watch?v=" + videoID + "&lc=" + cr.ID
	}
	if t := parseTime(cr.Snippet.PublishedAt); !t.IsZero() {
		it.PublishedAt = &t
	}
	return it
}

// comments reads top-level comment threads of one video (relevance order,
// plain text) up to CommentPagesPerVideo pages. Disabled comments are skipped.
func (c *Client) comments(ctx context.Context, videoID, via, query string, res *model.FetchResult, log *slog.Logger) error {
	source := c.base + "/commentThreads?part=snippet&videoId=" + url.QueryEscape(videoID)
	token := ""
	for page := 0; page < c.cfg.CommentPagesPerVideo; page++ {
		params := url.Values{"part": {"snippet"}, "videoId": {videoID}, "maxResults": {strconv.Itoa(commentsPage)},
			"order": {"relevance"}, "textFormat": {"plainText"}}
		if token != "" {
			params.Set("pageToken", token)
		}
		resp, err := c.call(ctx, "/commentThreads", params, false, res, log)
		if err != nil {
			if isAPIError(err, 0, "commentsDisabled", "videoNotFound", "forbidden") || isAPIError(err, 404) {
				log.Info("youtube comments unavailable", "video", videoID, "err", err)
				return nil
			}
			return permanentIfAPI(err)
		}
		res.Payloads = append(res.Payloads, payloadOf(resp))
		idx := len(res.Payloads) - 1
		var body struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				Snippet struct {
					VideoID         string          `json:"videoId"`
					TopLevelComment commentResource `json:"topLevelComment"`
					TotalReplyCount int64           `json:"totalReplyCount"`
				} `json:"snippet"`
			} `json:"items"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return fmt.Errorf("youtube: decode commentThreads: %w", err)
		}
		for _, th := range body.Items {
			cr := th.Snippet.TopLevelComment
			if cr.ID == "" {
				continue
			}
			it := commentItem(cr, videoID, idx)
			it.Metrics["reply_count"] = th.Snippet.TotalReplyCount
			it.DiscoveredVia, it.Query, it.SourceURL = via, query, source
			res.Items = append(res.Items, it)
		}
		if body.NextPageToken == "" {
			break
		}
		token = body.NextPageToken
	}
	return nil
}

// RefreshVideos re-fetches videos by id (videos.list, 50 per call) for the
// 30-day policy refresh. missing lists ids YouTube no longer returns.
func (c *Client) RefreshVideos(ctx context.Context, ids []string, log *slog.Logger) (model.FetchResult, []string, error) {
	if log == nil {
		log = c.log
	}
	var res model.FetchResult
	vs, err := c.videos(ctx, ids, &res, log)
	if err != nil {
		return res, nil, err
	}
	got := map[string]bool{}
	for _, v := range vs {
		got[v.item.ExternalID] = true
		res.Items = append(res.Items, v.item)
	}
	return res, missingOf(ids, got), nil
}

// RefreshComments re-fetches comments by id (comments.list, 50 per call).
func (c *Client) RefreshComments(ctx context.Context, ids []string, log *slog.Logger) (model.FetchResult, []string, error) {
	if log == nil {
		log = c.log
	}
	var res model.FetchResult
	got := map[string]bool{}
	for start := 0; start < len(ids); start += idsPerCall {
		batch := ids[start:min(len(ids), start+idsPerCall)]
		params := url.Values{"part": {"snippet"}, "id": {strings.Join(batch, ",")}, "textFormat": {"plainText"}}
		resp, err := c.call(ctx, "/comments", params, false, &res, log)
		if err != nil {
			return res, nil, permanentIfAPI(err)
		}
		res.Payloads = append(res.Payloads, payloadOf(resp))
		idx := len(res.Payloads) - 1
		var body struct {
			Items []commentResource `json:"items"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return res, nil, fmt.Errorf("youtube: decode comments: %w", err)
		}
		for _, cr := range body.Items {
			got[cr.ID] = true
			res.Items = append(res.Items, commentItem(cr, cr.Snippet.VideoID, idx))
		}
	}
	return res, missingOf(ids, got), nil
}

func missingOf(ids []string, got map[string]bool) []string {
	var missing []string
	for _, id := range ids {
		if !got[id] {
			missing = append(missing, id)
		}
	}
	return missing
}
