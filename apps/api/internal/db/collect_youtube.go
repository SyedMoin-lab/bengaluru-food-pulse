package db

import (
	"context"
	"fmt"
	"time"
)

// StaleItem is an item due for a policy refresh.
type StaleItem struct {
	ID         int64
	ExternalID string
	Kind       string
}

// StaleItems lists items of platform/kind whose refreshed_at is before
// `before`, oldest first (YouTube 30-day refresh).
func StaleItems(ctx context.Context, q DBTX, platform, kind string, before time.Time, limit int) ([]StaleItem, error) {
	rows, err := q.Query(ctx, `
		SELECT id, external_id, kind FROM items
		WHERE platform = $1 AND kind = $2 AND deleted_at IS NULL AND refreshed_at < $3
		ORDER BY refreshed_at, id
		LIMIT $4`, platform, kind, before, limit)
	if err != nil {
		return nil, fmt.Errorf("stale items: %w", err)
	}
	defer rows.Close()
	var out []StaleItem
	for rows.Next() {
		var s StaleItem
		if err := rows.Scan(&s.ID, &s.ExternalID, &s.Kind); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DeletePlatformItems hard-deletes items of platform (and their child
// comments), plus every snapshot referenced by their item_sources whose URL
// starts with snapshotURLPrefix. Used where a platform policy requires the
// data to be gone (YouTube), so this is not a soft delete.
func DeletePlatformItems(ctx context.Context, q DBTX, platform string, ids []int64, snapshotURLPrefix string) (items, snapshots int64, err error) {
	if len(ids) == 0 {
		return 0, 0, nil
	}
	if snapshotURLPrefix != "" {
		tag, err := q.Exec(ctx, `
			DELETE FROM snapshots
			WHERE left(url, length($3)) = $3
			  AND id IN (SELECT s.snapshot_id FROM item_sources s
			             JOIN items i ON i.id = s.item_id
			             WHERE i.platform = $1 AND (i.id = ANY($2) OR i.parent_item_id = ANY($2))
			               AND s.snapshot_id IS NOT NULL)`, platform, ids, snapshotURLPrefix)
		if err != nil {
			return 0, 0, fmt.Errorf("delete item snapshots: %w", err)
		}
		snapshots = tag.RowsAffected()
	}
	tag, err := q.Exec(ctx, `
		DELETE FROM items WHERE platform = $1 AND (id = ANY($2) OR parent_item_id = ANY($2))`, platform, ids)
	if err != nil {
		return 0, snapshots, fmt.Errorf("delete items: %w", err)
	}
	return tag.RowsAffected(), snapshots, nil
}

// ExpiredItemIDs lists items of platform whose last refresh is older than
// before (including soft-deleted ones).
func ExpiredItemIDs(ctx context.Context, q DBTX, platform string, before time.Time, limit int) ([]int64, error) {
	rows, err := q.Query(ctx, `
		SELECT id FROM items WHERE platform = $1 AND refreshed_at < $2 ORDER BY id LIMIT $3`, platform, before, limit)
	if err != nil {
		return nil, fmt.Errorf("expired items: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DeleteSnapshotsBefore removes snapshots whose URL starts with urlPrefix and
// that were fetched before `before`.
func DeleteSnapshotsBefore(ctx context.Context, q DBTX, urlPrefix string, before time.Time) (int64, error) {
	if urlPrefix == "" {
		return 0, fmt.Errorf("DeleteSnapshotsBefore: empty url prefix")
	}
	tag, err := q.Exec(ctx, `DELETE FROM snapshots WHERE left(url, length($1)) = $1 AND fetched_at < $2`, urlPrefix, before)
	if err != nil {
		return 0, fmt.Errorf("delete old snapshots: %w", err)
	}
	return tag.RowsAffected(), nil
}
