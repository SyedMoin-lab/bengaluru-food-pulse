package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnrichItem is the LLM tier's view of an item.
type EnrichItem struct {
	ID               int64
	Platform         string
	Kind             string
	URL              string
	Title            string
	BodyText         string
	PublishedAt      *time.Time
	Version          int
	ProcessedVersion int
	Deleted          bool
	DuplicateOf      *int64
	RegionID         int64
	RegionStrength   float64
	RegionName       string // the item region name
	ParentItemID     *int64
	// TargetRegion names the regions of the targets that discovered the item
	// (or its parent), else the item region name.
	TargetRegion string
	EnrichReason string
	// MetricMax is the largest of metrics score / likes / like_count /
	// views / view_count (0 when none), used for the high-value rule.
	MetricMax float64
}

// GetEnrichItem loads an item for the LLM tier (ErrNotFound if missing).
func GetEnrichItem(ctx context.Context, q DBTX, id int64) (EnrichItem, error) {
	var it EnrichItem
	err := q.QueryRow(ctx, `
		SELECT i.id, i.platform, i.kind, COALESCE(i.url, ''), COALESCE(i.title, ''),
		       COALESCE(i.body_text, i.body_raw, ''), i.published_at, i.version, i.processed_version,
		       i.deleted_at IS NOT NULL, i.duplicate_of, COALESCE(i.region_id, 0), COALESCE(i.region_strength, 0)::float8,
		       COALESCE(r.name, ''), i.parent_item_id, COALESCE(i.enrich_reason, ''),
		       GREATEST(0, COALESCE((SELECT max(CASE WHEN jsonb_typeof(v) = 'number' THEN v::text::float8 END)
		                             FROM jsonb_each(i.metrics) AS m(k, v)
		                             WHERE k IN ('score','likes','like_count','views','view_count')), 0))
		FROM items i LEFT JOIN regions r ON r.id = i.region_id
		WHERE i.id = $1`, id).
		Scan(&it.ID, &it.Platform, &it.Kind, &it.URL, &it.Title, &it.BodyText, &it.PublishedAt, &it.Version,
			&it.ProcessedVersion, &it.Deleted, &it.DuplicateOf, &it.RegionID, &it.RegionStrength, &it.RegionName,
			&it.ParentItemID, &it.EnrichReason, &it.MetricMax)
	if errors.Is(err, pgx.ErrNoRows) {
		return it, ErrNotFound
	}
	if err != nil {
		return it, fmt.Errorf("load enrich item %d: %w", id, err)
	}
	ids, err := ItemTargetRegionIDs(ctx, q, it.ID, it.ParentItemID)
	if err != nil {
		return it, err
	}
	it.TargetRegion = it.RegionName
	if len(ids) > 0 {
		if err := q.QueryRow(ctx, `SELECT COALESCE(string_agg(name, ', ' ORDER BY id), '') FROM regions WHERE id = ANY($1)`, ids).
			Scan(&it.TargetRegion); err != nil {
			return it, fmt.Errorf("target region names: %w", err)
		}
	}
	return it, nil
}

// LockEnrichItem re-reads version and deletion under a row lock inside the
// apply transaction (the version guard).
func LockEnrichItem(ctx context.Context, tx pgx.Tx, id int64) (version int, deleted bool, err error) {
	err = tx.QueryRow(ctx, `SELECT version, deleted_at IS NOT NULL FROM items WHERE id = $1 FOR UPDATE`, id).
		Scan(&version, &deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// LLMExtractionExists reports whether an extraction row exists for the key.
func LLMExtractionExists(ctx context.Context, q DBTX, itemID int64, version int, method, promptSHA string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM extractions
		WHERE item_id = $1 AND item_version = $2 AND method = $3 AND prompt_sha256 = $4)`,
		itemID, version, method, promptSHA).Scan(&ok)
	return ok, err
}

// LLMExtraction is one extractions row written by the LLM tier.
type LLMExtraction struct {
	ItemID             int64
	ItemVersion        int
	Method             string
	Model              string
	PromptID           string
	PromptSHA256       string
	Output             any
	Confidence         float64
	InjectionSuspected bool
	LedgerID           *int64
}

// InsertLLMExtraction inserts the row unless (item, version, method,
// prompt_sha256) exists; inserted=false means another run already applied
// this extraction and the caller must write nothing else.
func InsertLLMExtraction(ctx context.Context, q DBTX, e LLMExtraction) (inserted bool, err error) {
	out, err := json.Marshal(e.Output)
	if err != nil {
		return false, err
	}
	tag, err := q.Exec(ctx, `
		INSERT INTO extractions (item_id, item_version, method, model, prompt_id, prompt_sha256, output, confidence,
		                         injection_suspected, ledger_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT ON CONSTRAINT extractions_idempotent_uq DO NOTHING`,
		e.ItemID, e.ItemVersion, e.Method, e.Model, e.PromptID, e.PromptSHA256, out, e.Confidence,
		e.InjectionSuspected, e.LedgerID)
	if err != nil {
		return false, fmt.Errorf("insert extraction: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RuleMentionExists reports whether a rule method (alias/trigram) already
// linked the restaurant to the item (LLM agreement).
func RuleMentionExists(ctx context.Context, q DBTX, restaurantID, itemID int64) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mentions WHERE restaurant_id = $1 AND item_id = $2
		AND method IN ('alias','trigram'))`, restaurantID, itemID).Scan(&ok)
	return ok, err
}

// RunTrigger returns crawl_runs.trigger ("" when the run is gone).
func RunTrigger(ctx context.Context, q DBTX, runID int64) (string, error) {
	var t string
	err := q.QueryRow(ctx, `SELECT trigger FROM crawl_runs WHERE id = $1`, runID).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return t, err
}

// EnqueueBatchPending queues an item version for the Claude batch tier
// (idempotent); added=false when it was already queued.
func EnqueueBatchPending(ctx context.Context, q DBTX, itemID int64, version int, runID, jobID *int64) (bool, error) {
	tag, err := q.Exec(ctx, `
		INSERT INTO llm_batch_pending (item_id, version, run_id, job_id) VALUES ($1, $2, $3, $4)
		ON CONFLICT (item_id, version) DO NOTHING`, itemID, version, runID, jobID)
	if err != nil {
		return false, fmt.Errorf("enqueue batch pending: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// BackfillCandidates lists items handed to the LLM tier (enrich_reason set,
// processed at their current version) with no ollama/claude extraction for
// that version, oldest first.
func BackfillCandidates(ctx context.Context, q DBTX, limit int) ([][2]int64, error) {
	rows, err := q.Query(ctx, `
		SELECT i.id, i.version FROM items i
		WHERE i.enrich_reason IS NOT NULL AND i.deleted_at IS NULL AND i.processed_version = i.version
		  AND NOT EXISTS (SELECT 1 FROM extractions e WHERE e.item_id = i.id AND e.item_version = i.version
		                  AND e.method IN ('ollama','claude'))
		ORDER BY i.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]int64, error) {
		var a [2]int64
		err := r.Scan(&a[0], &a[1])
		return a, err
	})
}
