package db

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ItemFilter selects items for GET /api/items.
type ItemFilter struct {
	Platform          string
	RegionID          int64 // 0: any; otherwise the region and its descendants
	Q                 string
	MinConfidence     *float64
	IncludeDuplicates bool
	Limit             int
	// Keyset position (exclusive): the last row of the previous page.
	After *ItemCursor
}

// ItemCursor is a keyset position over (rank DESC, published_at DESC NULLS
// LAST, id DESC). Rank is a 6-decimal string so equality is exact.
type ItemCursor struct {
	Rank        string     `json:"r"`
	PublishedAt *time.Time `json:"p"`
	ID          int64      `json:"i"`
}

// ItemSummary is one row of GET /api/items.
type ItemSummary struct {
	ID            int64           `json:"id"`
	Platform      string          `json:"platform"`
	Kind          string          `json:"kind"`
	ExternalID    string          `json:"external_id"`
	URL           *string         `json:"url"`
	Title         *string         `json:"title"`
	Snippet       string          `json:"snippet"`
	AuthorHash    *string         `json:"author_hash"`
	PublishedAt   *time.Time      `json:"published_at"`
	Metrics       json.RawMessage `json:"metrics"`
	Images        []string        `json:"images"`
	RegionID      *int64          `json:"region_id"`
	RegionName    *string         `json:"region_name"`
	FoodScore     *float32        `json:"food_score"`
	FoodRelated   *bool           `json:"food_related"`
	DuplicateOf   *int64          `json:"duplicate_of"`
	MentionCount  int             `json:"mention_count"`
	MaxConfidence *float32        `json:"max_confidence"`
	Rank          string          `json:"rank,omitempty"`
}

// ListItems returns up to f.Limit items and the cursor of the last row when
// another page may exist.
func ListItems(ctx context.Context, q DBTX, f ItemFilter) ([]ItemSummary, *ItemCursor, error) {
	hasCursor := f.After != nil
	var cPub *time.Time
	var cID int64
	cRank := "0"
	if hasCursor {
		cPub, cID, cRank = f.After.PublishedAt, f.After.ID, f.After.Rank
	}
	rows, err := q.Query(ctx, `
		WITH RECURSIVE reg AS (
		    SELECT id FROM regions WHERE id = $2
		    UNION ALL
		    SELECT r.id FROM regions r JOIN reg ON r.parent_id = reg.id
		), base AS (
		    SELECT i.*,
		           CASE WHEN $3 = '' THEN 0::numeric
		                ELSE round(ts_rank_cd(i.tsv, websearch_to_tsquery('english', $3))::numeric, 6) END AS rank
		    FROM items i
		    WHERE i.deleted_at IS NULL
		      AND ($5 OR i.duplicate_of IS NULL)
		      AND ($1 = '' OR i.platform = $1)
		      AND ($2 = 0 OR i.region_id IN (SELECT id FROM reg))
		      AND ($3 = '' OR i.tsv @@ websearch_to_tsquery('english', $3))
		      AND ($4::float8 IS NULL OR EXISTS (
		          SELECT 1 FROM mentions m WHERE m.item_id = i.id AND m.confidence >= $4::float8))
		)
		SELECT b.id, b.platform, b.kind, b.external_id, b.url, b.title, left(COALESCE(b.body_text, ''), 280),
		       b.author_hash, b.published_at, b.metrics, b.images, b.region_id, rg.name, b.food_score, b.food_related,
		       b.duplicate_of,
		       (SELECT count(*) FROM mentions m WHERE m.item_id = b.id),
		       (SELECT max(m.confidence) FROM mentions m WHERE m.item_id = b.id),
		       b.rank::text
		FROM base b LEFT JOIN regions rg ON rg.id = b.region_id
		WHERE NOT $6 OR b.rank < $9::text::numeric OR (b.rank = $9::text::numeric AND (
		      ($7::timestamptz IS NOT NULL AND (b.published_at < $7 OR (b.published_at = $7 AND b.id < $8) OR b.published_at IS NULL))
		   OR ($7::timestamptz IS NULL AND b.published_at IS NULL AND b.id < $8)))
		ORDER BY b.rank DESC, b.published_at DESC NULLS LAST, b.id DESC
		LIMIT $10`,
		f.Platform, f.RegionID, f.Q, f.MinConfidence, f.IncludeDuplicates, hasCursor, cPub, cID, cRank, f.Limit+1)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []ItemSummary{}
	for rows.Next() {
		var it ItemSummary
		if err := rows.Scan(&it.ID, &it.Platform, &it.Kind, &it.ExternalID, &it.URL, &it.Title, &it.Snippet,
			&it.AuthorHash, &it.PublishedAt, &it.Metrics, &it.Images, &it.RegionID, &it.RegionName, &it.FoodScore,
			&it.FoodRelated, &it.DuplicateOf, &it.MentionCount, &it.MaxConfidence, &it.Rank); err != nil {
			return nil, nil, err
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *ItemCursor
	if len(out) > f.Limit {
		out = out[:f.Limit]
		last := out[len(out)-1]
		next = &ItemCursor{Rank: last.Rank, PublishedAt: last.PublishedAt, ID: last.ID}
	}
	if f.Q == "" {
		for i := range out {
			out[i].Rank = ""
		}
	}
	return out, next, nil
}

// ItemDetail is the structured view of one item.
type ItemDetail struct {
	ID             int64           `json:"id"`
	Platform       string          `json:"platform"`
	Kind           string          `json:"kind"`
	ExternalID     string          `json:"external_id"`
	ParentItemID   *int64          `json:"parent_item_id"`
	Title          *string         `json:"title"`
	URL            *string         `json:"url"`
	AuthorHash     *string         `json:"author_hash"`
	PublishedAt    *time.Time      `json:"published_at"`
	Metrics        json.RawMessage `json:"metrics"`
	Links          []string        `json:"links"`
	Images         []string        `json:"images"`
	Region         *APIItemRegion  `json:"region"`
	FoodScore      *float32        `json:"food_score"`
	FoodRelated    *bool           `json:"food_related"`
	Version        int             `json:"version"`
	DuplicateOf    *int64          `json:"duplicate_of"`
	DeletedAt      *time.Time      `json:"deleted_at"`
	FirstSeenAt    time.Time       `json:"first_seen_at"`
	LastSeenAt     time.Time       `json:"last_seen_at"`
	Mentions       []MentionRow    `json:"mentions"`
	Extractions    []APIExtraction `json:"extractions"`
	BodyMD         string          `json:"-"`
	regionID       *int64
	regionName     *string
	regionLevel    *string
	regionMethod   *string
	regionStrength *float32
}

// APIItemRegion is the region an item was assigned to and how.
type APIItemRegion struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Level    string   `json:"level"`
	Method   *string  `json:"method"`
	Strength *float32 `json:"strength"`
}

// APIExtraction is one extractions row.
type APIExtraction struct {
	ID                 int64           `json:"id"`
	ItemVersion        int             `json:"item_version"`
	Method             string          `json:"method"`
	Model              *string         `json:"model"`
	PromptID           *string         `json:"prompt_id"`
	PromptVersion      *string         `json:"prompt_version"` // prompt_sha256
	Confidence         *float32        `json:"confidence"`
	InjectionSuspected bool            `json:"injection_suspected"`
	Output             json.RawMessage `json:"output"`
	CreatedAt          time.Time       `json:"created_at"`
}

// GetItemDetail loads the structured view.
func GetItemDetail(ctx context.Context, q DBTX, id int64) (ItemDetail, error) {
	var d ItemDetail
	err := q.QueryRow(ctx, `
		SELECT i.id, i.platform, i.kind, i.external_id, i.parent_item_id, i.title, i.url, i.author_hash, i.published_at,
		       i.metrics, i.links, i.images, i.region_id, r.name, r.level, i.region_method, i.region_strength,
		       i.food_score, i.food_related, i.version, i.duplicate_of, i.deleted_at, i.first_seen_at, i.last_seen_at,
		       COALESCE(i.body_md, '')
		FROM items i LEFT JOIN regions r ON r.id = i.region_id WHERE i.id = $1`, id).Scan(
		&d.ID, &d.Platform, &d.Kind, &d.ExternalID, &d.ParentItemID, &d.Title, &d.URL, &d.AuthorHash, &d.PublishedAt,
		&d.Metrics, &d.Links, &d.Images, &d.regionID, &d.regionName, &d.regionLevel, &d.regionMethod, &d.regionStrength,
		&d.FoodScore, &d.FoodRelated, &d.Version, &d.DuplicateOf, &d.DeletedAt, &d.FirstSeenAt, &d.LastSeenAt, &d.BodyMD)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	if d.regionID != nil && d.regionName != nil {
		d.Region = &APIItemRegion{ID: *d.regionID, Name: *d.regionName, Level: *d.regionLevel, Method: d.regionMethod, Strength: d.regionStrength}
	}
	if d.Mentions, err = ListMentions(ctx, q, MentionFilter{ItemID: id, Limit: 500}); err != nil {
		return d, err
	}
	rows, err := q.Query(ctx, `
		SELECT id, item_version, method, model, prompt_id, prompt_sha256, confidence, injection_suspected, output, created_at
		FROM extractions WHERE item_id = $1 ORDER BY created_at DESC, id DESC`, id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	d.Extractions = []APIExtraction{}
	for rows.Next() {
		var e APIExtraction
		if err := rows.Scan(&e.ID, &e.ItemVersion, &e.Method, &e.Model, &e.PromptID, &e.PromptVersion, &e.Confidence,
			&e.InjectionSuspected, &e.Output, &e.CreatedAt); err != nil {
			return d, err
		}
		d.Extractions = append(d.Extractions, e)
	}
	return d, rows.Err()
}

// APIItemSource is one item_sources row with its run and snapshot context.
type APIItemSource struct {
	Label         string     `json:"label"`
	ID            int64      `json:"id"`
	SourceURL     string     `json:"source_url"`
	DiscoveredVia string     `json:"discovered_via"`
	Query         *string    `json:"query"`
	RunID         *int64     `json:"run_id"`
	RunTrigger    *string    `json:"run_trigger"`
	JobID         *int64     `json:"job_id"`
	SnapshotID    *int64     `json:"snapshot_id"`
	FetchedAt     time.Time  `json:"fetched_at"`
	HTTPStatus    *int       `json:"http_status"`
	SeenCount     int        `json:"seen_count"`
	FirstSeenAt   time.Time  `json:"first_seen_at"`
	LastSeenAt    *time.Time `json:"last_seen_at"`
}

// ListItemSources returns an item's sources in discovery order.
func ListItemSources(ctx context.Context, q DBTX, itemID int64) ([]APIItemSource, error) {
	rows, err := q.Query(ctx, `
		SELECT s.id, s.source_url, s.discovered_via, s.query, s.run_id, r.trigger, s.job_id, s.snapshot_id,
		       COALESCE(sn.fetched_at, s.first_seen_at), COALESCE(s.http_status, sn.http_status), s.seen_count,
		       s.first_seen_at, s.last_seen_at
		FROM item_sources s
		LEFT JOIN crawl_runs r ON r.id = s.run_id
		LEFT JOIN snapshots sn ON sn.id = s.snapshot_id
		WHERE s.item_id = $1 ORDER BY s.first_seen_at, s.id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIItemSource{}
	for rows.Next() {
		var s APIItemSource
		if err := rows.Scan(&s.ID, &s.SourceURL, &s.DiscoveredVia, &s.Query, &s.RunID, &s.RunTrigger, &s.JobID,
			&s.SnapshotID, &s.FetchedAt, &s.HTTPStatus, &s.SeenCount, &s.FirstSeenAt, &s.LastSeenAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// LatestItemSnapshotID is the snapshot of the most recently seen source that
// has one (ErrNotFound when none does).
func LatestItemSnapshotID(ctx context.Context, q DBTX, itemID int64) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, `
		SELECT snapshot_id FROM item_sources WHERE item_id = $1 AND snapshot_id IS NOT NULL
		ORDER BY last_seen_at DESC, first_seen_at DESC, id DESC LIMIT 1`, itemID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// APISnapshot is a raw capture.
type APISnapshot struct {
	ID         int64     `json:"id"`
	SHA256     string    `json:"sha256"`
	URL        *string   `json:"url"`
	Mime       string    `json:"mime"`
	FetchedAt  time.Time `json:"fetched_at"`
	HTTPStatus *int      `json:"http_status"`
	Raw        []byte    `json:"-"`
}

// GetSnapshot loads one snapshot.
func GetSnapshot(ctx context.Context, q DBTX, id int64) (APISnapshot, error) {
	var s APISnapshot
	var sum []byte
	err := q.QueryRow(ctx, `SELECT id, sha256, url, mime, raw, fetched_at, http_status FROM snapshots WHERE id = $1`, id).
		Scan(&s.ID, &sum, &s.URL, &s.Mime, &s.Raw, &s.FetchedAt, &s.HTTPStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNotFound
	}
	s.SHA256 = hex.EncodeToString(sum)
	return s, err
}

// ItemExists reports whether an item id exists.
func ItemExists(ctx context.Context, q DBTX, id int64) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM items WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}
