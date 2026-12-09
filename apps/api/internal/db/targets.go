package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"bengaluru-food-pulse/api/internal/model"
)

const targetCols = `id, platform, kind, value, region_id, enabled, cadence, budget_items, budget_pages, created_at, updated_at`

func scanTarget(row pgx.Row) (model.Target, error) {
	var t model.Target
	var platform string
	err := row.Scan(&t.ID, &platform, &t.Kind, &t.Value, &t.RegionID, &t.Enabled, &t.Cadence,
		&t.BudgetItems, &t.BudgetPages, &t.CreatedAt, &t.UpdatedAt)
	t.Platform = model.Platform(platform)
	return t, err
}

type TargetFilter struct {
	Platform    string
	EnabledOnly bool
	IDs         []int64
}

func ListTargets(ctx context.Context, q DBTX, f TargetFilter) ([]model.Target, error) {
	rows, err := q.Query(ctx, `SELECT `+targetCols+` FROM targets
		WHERE ($1 = '' OR platform = $1)
		  AND (NOT $2 OR enabled)
		  AND (cardinality($3::bigint[]) = 0 OR id = ANY($3))
		ORDER BY platform, kind, value`, f.Platform, f.EnabledOnly, nonNilIDs(f.IDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Target
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ErrNotFound is returned by single-row getters.
var ErrNotFound = errors.New("not found")

func GetTarget(ctx context.Context, q DBTX, id int64) (model.Target, error) {
	t, err := scanTarget(q.QueryRow(ctx, `SELECT `+targetCols+` FROM targets WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

type NewTarget struct {
	Platform    string
	Kind        string
	Value       string
	RegionID    *int64
	Enabled     *bool
	Cadence     string
	BudgetItems *int
	BudgetPages *int
}

// CreateTarget inserts a target; an existing (platform, kind, value) returns
// the existing row with created=false.
func CreateTarget(ctx context.Context, q DBTX, n NewTarget) (model.Target, bool, error) {
	t, err := scanTarget(q.QueryRow(ctx, `
		INSERT INTO targets (platform, kind, value, region_id, enabled, cadence, budget_items, budget_pages)
		VALUES ($1, $2, $3, $4, COALESCE($5, true), COALESCE(NULLIF($6, ''), 'mwf'),
		        COALESCE($7, 200), COALESCE($8, 5))
		ON CONFLICT ON CONSTRAINT targets_platform_kind_value_uq DO NOTHING
		RETURNING `+targetCols,
		n.Platform, n.Kind, n.Value, n.RegionID, n.Enabled, n.Cadence, n.BudgetItems, n.BudgetPages))
	if err == nil {
		return t, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return t, false, fmt.Errorf("create target: %w", err)
	}
	t, err = scanTarget(q.QueryRow(ctx, `SELECT `+targetCols+` FROM targets WHERE platform = $1 AND kind = $2 AND value = $3`,
		n.Platform, n.Kind, n.Value))
	return t, false, err
}

type TargetPatch struct {
	RegionID    *int64
	ClearRegion bool
	Enabled     *bool
	Cadence     *string
	BudgetItems *int
	BudgetPages *int
}

func PatchTarget(ctx context.Context, q DBTX, id int64, p TargetPatch) (model.Target, error) {
	t, err := scanTarget(q.QueryRow(ctx, `
		UPDATE targets SET
		    region_id    = CASE WHEN $2 THEN NULL ELSE COALESCE($3, region_id) END,
		    enabled      = COALESCE($4, enabled),
		    cadence      = COALESCE($5, cadence),
		    budget_items = COALESCE($6, budget_items),
		    budget_pages = COALESCE($7, budget_pages),
		    updated_at   = now()
		WHERE id = $1
		RETURNING `+targetCols, id, p.ClearRegion, p.RegionID, p.Enabled, p.Cadence, p.BudgetItems, p.BudgetPages))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func nonNilIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}
