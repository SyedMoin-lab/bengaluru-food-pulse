package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"bengaluru-food-pulse/api/internal/model"
)

// GetCursor returns a target's cursor, or a zero cursor if it has never run.
func GetCursor(ctx context.Context, q DBTX, targetID int64) (model.Cursor, error) {
	c := model.Cursor{TargetID: targetID}
	var wid, tok *string
	err := q.QueryRow(ctx, `
		SELECT watermark_ts, watermark_id, next_page_token, last_run_id
		FROM source_cursors WHERE target_id = $1`, targetID).
		Scan(&c.WatermarkTS, &wid, &tok, &c.LastRunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("get cursor %d: %w", targetID, err)
	}
	if wid != nil {
		c.WatermarkID = *wid
	}
	if tok != nil {
		c.NextPageToken = *tok
	}
	return c, nil
}

// SaveCursor advances a cursor. Call it inside the same transaction as the
// item upserts it covers, so a failed batch never moves the watermark.
// A watermark never moves backwards: the later of old and new timestamps wins.
func SaveCursor(ctx context.Context, tx pgx.Tx, c model.Cursor, runID *int64) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO source_cursors (target_id, watermark_ts, watermark_id, next_page_token, last_run_id, updated_at)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, now())
		ON CONFLICT (target_id) DO UPDATE SET
		    watermark_ts    = GREATEST(source_cursors.watermark_ts, EXCLUDED.watermark_ts),
		    watermark_id    = CASE WHEN EXCLUDED.watermark_ts IS NOT NULL
		                                AND (source_cursors.watermark_ts IS NULL
		                                     OR EXCLUDED.watermark_ts >= source_cursors.watermark_ts)
		                           THEN COALESCE(EXCLUDED.watermark_id, source_cursors.watermark_id)
		                           ELSE source_cursors.watermark_id END,
		    next_page_token = EXCLUDED.next_page_token,
		    last_run_id     = COALESCE(EXCLUDED.last_run_id, source_cursors.last_run_id),
		    updated_at      = now()`,
		c.TargetID, c.WatermarkTS, c.WatermarkID, c.NextPageToken, runID)
	if err != nil {
		return fmt.Errorf("save cursor %d: %w", c.TargetID, err)
	}
	return nil
}

// Overlap returns the watermark minus the configured overlap, or nil.
func Overlap(c model.Cursor, d time.Duration) *time.Time {
	if c.WatermarkTS == nil {
		return nil
	}
	t := c.WatermarkTS.Add(-d)
	return &t
}
