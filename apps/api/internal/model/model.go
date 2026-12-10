// Package model holds the plain types shared by connectors, pipeline, jobs
// and the API. It has no dependencies on other internal packages.
package model

import "time"

type Platform string

const (
	YouTube   Platform = "youtube"
	Instagram Platform = "instagram"
	Reddit    Platform = "reddit"
)

// Target kinds.
const (
	KindChannel   = "channel"
	KindQuery     = "query"
	KindIGAccount = "ig_account"
	KindHashtag   = "hashtag"
	KindSubreddit = "subreddit"
)

// Item kinds.
const (
	ItemVideo   = "video"
	ItemPost    = "post"
	ItemComment = "comment"
)

// item_sources.discovered_via values.
const (
	ViaYTSearch          = "yt_search"
	ViaYTChannelPlaylist = "yt_channel_playlist"
	ViaIGAccount         = "ig_account"
	ViaIGHashtag         = "ig_hashtag"
	ViaRedditListing     = "reddit_listing"
	ViaRedditCommentTree = "reddit_comment_tree"
	ViaManual            = "manual"
)

// Body formats stored in items.body_format.
const (
	FormatText     = "text"
	FormatMarkdown = "markdown"
	FormatHTML     = "html"
)

// Run triggers.
const (
	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
	TriggerCatchup  = "catchup"
	TriggerPrompt   = "prompt"
)

type Target struct {
	ID          int64     `json:"id"`
	Platform    Platform  `json:"platform"`
	Kind        string    `json:"kind"`
	Value       string    `json:"value"`
	RegionID    *int64    `json:"region_id"`
	Enabled     bool      `json:"enabled"`
	Cadence     string    `json:"cadence"`
	BudgetItems int       `json:"budget_items"`
	BudgetPages int       `json:"budget_pages"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Cursor is a target's incremental position (source_cursors row).
type Cursor struct {
	TargetID      int64      `json:"target_id"`
	WatermarkTS   *time.Time `json:"watermark_ts"`
	WatermarkID   string     `json:"watermark_id"`
	NextPageToken string     `json:"next_page_token"`
	LastRunID     *int64     `json:"last_run_id"`
}

// RawPayload is one HTTP response body exactly as fetched. It is stored in
// snapshots, content-addressed by sha256 of Body.
type RawPayload struct {
	URL        string
	MIME       string
	Body       []byte
	HTTPStatus int
	FetchedAt  time.Time
}

// FetchedItem is what a connector returns for one post, video or comment,
// before the processing pipeline runs. AuthorHandle is the raw handle: the
// fetch worker hashes it (pipeline.AuthorHash) and never stores it.
type FetchedItem struct {
	Platform         Platform
	ExternalID       string
	Kind             string // ItemVideo, ItemPost, ItemComment
	ParentExternalID string // for comments: the post/video external id
	URL              string
	Title            string
	Body             string // raw body as the platform returned it
	BodyFormat       string // FormatText, FormatMarkdown, FormatHTML
	AuthorHandle     string
	PublishedAt      *time.Time
	Metrics          map[string]any // score, num_comments, views, likes...
	Images           []string
	Links            []string
	PlatformLocation string // only when the platform itself reports a place

	// Provenance, written to item_sources.
	DiscoveredVia string // Via* constant
	Query         string // search query, subreddit, hashtag... (may be empty)
	SourceURL     string // the API URL that returned this item
	PayloadIndex  int    // index into FetchResult.Payloads of the response that held it
}

// FetchResult is one Fetch call's output.
type FetchResult struct {
	Items    []FetchedItem
	Payloads []RawPayload
	Next     Cursor // cursor to persist if (and only if) the upserts commit
	Pages    int    // pages actually requested
	Requests int    // HTTP requests made (for quota accounting)
	Units    int    // platform quota units used (YouTube)
	Done     bool   // true when the connector reached the watermark or ran out
}

// Region is one node in the region tree.
type Region struct {
	ID              int64     `json:"id"`
	Level           string    `json:"level"`
	ParentID        *int64    `json:"parent_id"`
	Name            string    `json:"name"`
	Lat             *float64  `json:"lat"`
	Lon             *float64  `json:"lon"`
	PincodePrefixes []string  `json:"pincode_prefixes"`
	Aliases         []string  `json:"aliases"`
	Children        []*Region `json:"children,omitempty"`
}
