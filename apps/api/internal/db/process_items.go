package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ProcessingItem is the process job's view of an item.
type ProcessingItem struct {
	ID               int64
	Platform         string
	Kind             string
	ParentItemID     *int64
	URL              string
	Title            string
	BodyRaw          string
	BodyFormat       string
	PlatformLocation string
	Links            []string
	Images           []string
	Version          int
	ProcessedVersion int
	Deleted          bool
	DuplicateOf      *int64
}

// GetProcessingItem loads an item for processing (ErrNotFound if missing).
func GetProcessingItem(ctx context.Context, q DBTX, id int64) (ProcessingItem, error) {
	var it ProcessingItem
	err := q.QueryRow(ctx, `
		SELECT id, platform, kind, parent_item_id, COALESCE(url, ''), COALESCE(title, ''), COALESCE(body_raw, ''),
		       body_format, COALESCE(platform_location, ''), links, images, version, processed_version,
		       deleted_at IS NOT NULL, duplicate_of
		FROM items WHERE id = $1`, id).
		Scan(&it.ID, &it.Platform, &it.Kind, &it.ParentItemID, &it.URL, &it.Title, &it.BodyRaw, &it.BodyFormat,
			&it.PlatformLocation, &it.Links, &it.Images, &it.Version, &it.ProcessedVersion, &it.Deleted, &it.DuplicateOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return it, ErrNotFound
	}
	if err != nil {
		return it, fmt.Errorf("load item %d: %w", id, err)
	}
	return it, nil
}

// ItemTargetRegionIDs returns the distinct regions of the targets that
// discovered the item (or its parent, for comments): item_sources ->
// crawl_jobs -> targets.region_id. Sources without a crawl job fall back to
// a target with the same platform and value as the source query (a
// subreddit name, a hashtag).
func ItemTargetRegionIDs(ctx context.Context, q DBTX, itemID int64, parentID *int64) ([]int64, error) {
	ids := []int64{itemID}
	if parentID != nil {
		ids = append(ids, *parentID)
	}
	rows, err := q.Query(ctx, `
		SELECT t.region_id
		FROM item_sources s
		JOIN crawl_jobs j ON j.id = s.job_id
		JOIN targets t ON t.id = j.target_id
		WHERE s.item_id = ANY($1) AND t.region_id IS NOT NULL
		UNION
		SELECT t.region_id
		FROM item_sources s
		JOIN items i ON i.id = s.item_id
		JOIN targets t ON t.platform = i.platform AND lower(t.value) = lower(s.query)
		WHERE s.item_id = ANY($1) AND s.job_id IS NULL AND s.query IS NOT NULL AND t.region_id IS NOT NULL
		ORDER BY 1`, ids)
	if err != nil {
		return nil, fmt.Errorf("item target regions: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ProcessedItem is everything the process job writes on the item row.
type ProcessedItem struct {
	ID             int64
	Version        int
	BodyMD         string
	BodyText       string
	Links          []string
	Images         []string
	ContentHash    []byte
	Simhash        *int64
	WordCount      int
	DuplicateOf    *int64
	RegionID       *int64
	RegionMethod   string
	RegionStrength *float64
	FoodScore      float64
	FoodRelated    bool
	FoodTerms      []string
	EnrichReason   string
}

// SaveProcessedItem writes the processed columns and marks the version done
// (processed_version = version, needs_processing = false). It only updates
// when the stored version still equals p.Version, the item is not deleted
// and, unless force is set, the version is not processed yet. It reports
// whether the row was updated; false means a newer version or another job
// got there first and the caller should roll back.
func SaveProcessedItem(ctx context.Context, q DBTX, p ProcessedItem, force bool) (bool, error) {
	tag, err := q.Exec(ctx, `
		UPDATE items SET
		    body_md = $3, body_text = $4, links = $5, images = $6, content_hash = $7, simhash = $8,
		    word_count = $9, duplicate_of = $10, region_id = $11, region_method = NULLIF($12, ''),
		    region_strength = $13, food_score = $14, food_related = $15, food_terms = $16,
		    enrich_reason = NULLIF($17, ''), processed_version = version, needs_processing = false
		WHERE id = $1 AND version = $2 AND deleted_at IS NULL AND ($18 OR processed_version < version)`,
		p.ID, p.Version, p.BodyMD, p.BodyText, nonNil(p.Links), nonNil(p.Images), p.ContentHash, p.Simhash,
		p.WordCount, p.DuplicateOf, p.RegionID, p.RegionMethod, p.RegionStrength, p.FoodScore, p.FoodRelated,
		nonNil(p.FoodTerms), p.EnrichReason, force)
	if err != nil {
		return false, fmt.Errorf("save processed item %d: %w", p.ID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// ProcessLockKey is the advisory lock that serializes the write phase of
// process jobs (dedup decision + row writes + commit), so two near-duplicate
// items processed at the same moment still see each other.
const ProcessLockKey int64 = 0x626670756c7365 // "bfpulse"

// LockProcessWrites takes the transaction-scoped process write lock.
func LockProcessWrites(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, ProcessLockKey); err != nil {
		return fmt.Errorf("process write lock: %w", err)
	}
	return nil
}

// RuleExtraction is one rule-based extraction row.
type RuleExtraction struct {
	ItemID       int64
	ItemVersion  int
	Method       string // alias | trigram
	PromptID     string // e.g. rules_v1
	PromptSHA256 string
	Output       any // marshalled to jsonb
	Confidence   *float64
}

// UpsertRuleExtraction writes a rule extraction idempotently on
// (item_id, item_version, method, prompt_sha256); an identical re-run leaves
// the row untouched.
func UpsertRuleExtraction(ctx context.Context, q DBTX, e RuleExtraction) error {
	out, err := json.Marshal(e.Output)
	if err != nil {
		return fmt.Errorf("marshal extraction output: %w", err)
	}
	_, err = q.Exec(ctx, `
		INSERT INTO extractions (item_id, item_version, method, model, prompt_id, prompt_sha256, output, confidence)
		VALUES ($1, $2, $3, NULL, $4, $5, $6, $7)
		ON CONFLICT ON CONSTRAINT extractions_idempotent_uq DO UPDATE SET
		    output = EXCLUDED.output, confidence = EXCLUDED.confidence, prompt_id = EXCLUDED.prompt_id
		WHERE (extractions.output, extractions.confidence, extractions.prompt_id)
		      IS DISTINCT FROM (EXCLUDED.output, EXCLUDED.confidence, EXCLUDED.prompt_id)`,
		e.ItemID, e.ItemVersion, e.Method, e.PromptID, e.PromptSHA256, out, e.Confidence)
	if err != nil {
		return fmt.Errorf("upsert %s extraction for item %d: %w", e.Method, e.ItemID, err)
	}
	return nil
}

// ItemRegion is an item's stored region resolution.
type ItemRegion struct {
	ItemID   int64
	Version  int
	RegionID *int64
	Method   string
	Strength float64
}

// GetItemRegion loads an item's region columns (ErrNotFound if missing).
func GetItemRegion(ctx context.Context, q DBTX, itemID int64) (ItemRegion, error) {
	r := ItemRegion{ItemID: itemID}
	err := q.QueryRow(ctx, `
		SELECT version, region_id, COALESCE(region_method, ''), COALESCE(round(region_strength::numeric, 4), 0)::float8
		FROM items WHERE id = $1 AND deleted_at IS NULL`, itemID).Scan(&r.Version, &r.RegionID, &r.Method, &r.Strength)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// SetItemRegion updates an item's region if the stored version still matches.
func SetItemRegion(ctx context.Context, q DBTX, r ItemRegion) (bool, error) {
	tag, err := q.Exec(ctx, `
		UPDATE items SET region_id = $3, region_method = NULLIF($4, ''), region_strength = $5
		WHERE id = $1 AND version = $2 AND deleted_at IS NULL
		  AND (region_id, region_method, region_strength) IS DISTINCT FROM ($3, NULLIF($4, ''), $5::real)`,
		r.ItemID, r.Version, r.RegionID, r.Method, r.Strength)
	if err != nil {
		return false, fmt.Errorf("set item region: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
