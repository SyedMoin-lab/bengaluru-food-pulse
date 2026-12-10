package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ItemUpsert is the fetch-time view of an item. Processing columns
// (body_md, body_text, content_hash, simhash, region) are filled later by the
// process job; they are never touched here.
type ItemUpsert struct {
	Platform         string
	ExternalID       string
	Kind             string
	ParentItemID     *int64
	URL              string
	Title            string
	BodyRaw          string
	BodyFormat       string
	AuthorHash       string // HMAC, never a raw handle
	PublishedAt      *time.Time
	Metrics          map[string]any
	Images           []string
	Links            []string
	PlatformLocation string
	RawHash          []byte // model.RawHash(title, body): change detection
}

type ItemUpsertResult struct {
	ID       int64
	Version  int
	Inserted bool // first time this (platform, external_id) was seen
	Changed  bool // inserted, or raw content differs from the stored version
}

// UpsertItem inserts or updates an item. The version is bumped and
// needs_processing set only when the raw content hash changed; metric-only
// updates (score, views) keep the version. A re-seen item is un-deleted.
func UpsertItem(ctx context.Context, q DBTX, in ItemUpsert) (ItemUpsertResult, error) {
	var r ItemUpsertResult
	if in.Platform == "" || in.ExternalID == "" || in.Kind == "" {
		return r, errors.New("UpsertItem: platform, external_id and kind are required")
	}
	if in.BodyFormat == "" {
		in.BodyFormat = "text"
	}
	metrics := in.Metrics
	if metrics == nil {
		metrics = map[string]any{}
	}
	mj, err := json.Marshal(metrics)
	if err != nil {
		return r, fmt.Errorf("marshal metrics: %w", err)
	}
	links, images := nonNil(in.Links), nonNil(in.Images)

	err = q.QueryRow(ctx, `
		WITH prev AS (
		    SELECT raw_hash FROM items WHERE platform = $1 AND external_id = $2
		)
		INSERT INTO items (platform, external_id, kind, parent_item_id, url, title, body_raw, body_format,
		                   author_hash, published_at, metrics, links, images, platform_location, raw_hash)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, NULLIF($9, ''), $10, $11, $12, $13,
		        NULLIF($14, ''), $15)
		ON CONFLICT ON CONSTRAINT items_platform_external_uq DO UPDATE SET
		    kind              = EXCLUDED.kind,
		    parent_item_id    = COALESCE(EXCLUDED.parent_item_id, items.parent_item_id),
		    url               = COALESCE(EXCLUDED.url, items.url),
		    title             = EXCLUDED.title,
		    body_raw          = EXCLUDED.body_raw,
		    body_format       = EXCLUDED.body_format,
		    author_hash       = COALESCE(EXCLUDED.author_hash, items.author_hash),
		    published_at      = COALESCE(EXCLUDED.published_at, items.published_at),
		    metrics           = items.metrics || EXCLUDED.metrics,
		    -- links/images are replaced by the pipeline's extraction on processing;
		    -- keep them when the content is unchanged (no reprocess will follow).
		    links             = CASE WHEN items.raw_hash IS DISTINCT FROM EXCLUDED.raw_hash
		                             THEN EXCLUDED.links ELSE items.links END,
		    images            = CASE WHEN items.raw_hash IS DISTINCT FROM EXCLUDED.raw_hash
		                             THEN EXCLUDED.images ELSE items.images END,
		    platform_location = COALESCE(EXCLUDED.platform_location, items.platform_location),
		    raw_hash          = EXCLUDED.raw_hash,
		    version           = items.version
		                        + CASE WHEN items.raw_hash IS DISTINCT FROM EXCLUDED.raw_hash THEN 1 ELSE 0 END,
		    needs_processing  = items.needs_processing OR items.raw_hash IS DISTINCT FROM EXCLUDED.raw_hash
		                        OR items.deleted_at IS NOT NULL,
		    deleted_at        = NULL,
		    last_seen_at      = now(),
		    refreshed_at      = now()
		RETURNING id, version, (xmax = 0), (SELECT raw_hash FROM prev) IS DISTINCT FROM $15::bytea`,
		in.Platform, in.ExternalID, in.Kind, in.ParentItemID, in.URL, in.Title, in.BodyRaw, in.BodyFormat,
		in.AuthorHash, in.PublishedAt, mj, links, images, in.PlatformLocation, in.RawHash,
	).Scan(&r.ID, &r.Version, &r.Inserted, &r.Changed)
	if err != nil {
		return r, fmt.Errorf("upsert item %s/%s: %w", in.Platform, in.ExternalID, err)
	}
	return r, nil
}

// ItemIDByExternal looks up an item id; ok is false when it does not exist.
func ItemIDByExternal(ctx context.Context, q DBTX, platform, externalID string) (id int64, ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT id FROM items WHERE platform = $1 AND external_id = $2`, platform, externalID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

// ItemSource is one discovery path for an item.
type ItemSource struct {
	ItemID        int64
	SourceURL     string // canonical, credential-free URL
	DiscoveredVia string
	Query         *string
	ParentItemID  *int64
	RunID         *int64
	JobID         *int64
	SnapshotID    *int64
	HTTPStatus    *int
}

// UpsertItemSource records a discovery path; seeing the same path again bumps
// seen_count and last_seen_at.
func UpsertItemSource(ctx context.Context, q DBTX, s ItemSource) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, `
		INSERT INTO item_sources (item_id, source_url, discovered_via, query, parent_item_id,
		                          run_id, job_id, snapshot_id, http_status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT ON CONSTRAINT item_sources_uq DO UPDATE SET
		    last_seen_at   = now(),
		    seen_count     = item_sources.seen_count + 1,
		    parent_item_id = COALESCE(EXCLUDED.parent_item_id, item_sources.parent_item_id),
		    run_id         = COALESCE(EXCLUDED.run_id, item_sources.run_id),
		    job_id         = COALESCE(EXCLUDED.job_id, item_sources.job_id),
		    snapshot_id    = COALESCE(EXCLUDED.snapshot_id, item_sources.snapshot_id),
		    http_status    = COALESCE(EXCLUDED.http_status, item_sources.http_status)
		RETURNING id`,
		s.ItemID, s.SourceURL, s.DiscoveredVia, s.Query, s.ParentItemID, s.RunID, s.JobID, s.SnapshotID, s.HTTPStatus,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert item_source: %w", err)
	}
	return id, nil
}

// Snapshot is a raw payload to store content-addressed.
type Snapshot struct {
	SHA256     []byte // sha256 of Raw
	URL        string // credential-free
	MIME       string
	Raw        []byte
	Markdown   *string
	FetchedAt  time.Time
	HTTPStatus int
}

// SaveSnapshot stores a payload once per sha256 and returns its id (existing
// or new). created is false when identical bytes were already stored.
func SaveSnapshot(ctx context.Context, q DBTX, s Snapshot) (id int64, created bool, err error) {
	if len(s.SHA256) != 32 {
		return 0, false, errors.New("SaveSnapshot: sha256 must be 32 bytes")
	}
	if s.FetchedAt.IsZero() {
		s.FetchedAt = time.Now()
	}
	err = q.QueryRow(ctx, `
		INSERT INTO snapshots (sha256, url, mime, raw, markdown, fetched_at, http_status)
		VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7)
		ON CONFLICT ON CONSTRAINT snapshots_sha256_uq DO NOTHING
		RETURNING id`,
		s.SHA256, s.URL, s.MIME, s.Raw, s.Markdown, s.FetchedAt, s.HTTPStatus).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, false, fmt.Errorf("insert snapshot: %w", err)
	}
	err = q.QueryRow(ctx, `SELECT id FROM snapshots WHERE sha256 = $1`, s.SHA256).Scan(&id)
	return id, false, err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
