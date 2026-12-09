package db

import (
	"context"

	"bengaluru-food-pulse/api/internal/model"
)

// ListRegions returns every region with its aliases, ordered parent-first.
func ListRegions(ctx context.Context, q DBTX) ([]*model.Region, error) {
	rows, err := q.Query(ctx, `
		SELECT r.id, r.level, r.parent_id, r.name, r.lat, r.lon, r.pincode_prefixes,
		       COALESCE(array_agg(a.alias ORDER BY a.alias) FILTER (WHERE a.alias IS NOT NULL), '{}')
		FROM regions r LEFT JOIN region_aliases a ON a.region_id = r.id
		GROUP BY r.id
		ORDER BY CASE r.level WHEN 'country' THEN 0 WHEN 'state' THEN 1 WHEN 'district' THEN 2
		                      WHEN 'city' THEN 3 ELSE 4 END, r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Region
	for rows.Next() {
		r := &model.Region{}
		if err := rows.Scan(&r.ID, &r.Level, &r.ParentID, &r.Name, &r.Lat, &r.Lon, &r.PincodePrefixes, &r.Aliases); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RegionTree links a flat region list into roots with Children set.
// The input slice elements are mutated (Children appended).
func RegionTree(flat []*model.Region) []*model.Region {
	byID := make(map[int64]*model.Region, len(flat))
	for _, r := range flat {
		r.Children = nil
		byID[r.ID] = r
	}
	var roots []*model.Region
	for _, r := range flat {
		if r.ParentID == nil {
			roots = append(roots, r)
			continue
		}
		if p, ok := byID[*r.ParentID]; ok {
			p.Children = append(p.Children, r)
		} else {
			roots = append(roots, r)
		}
	}
	return roots
}
