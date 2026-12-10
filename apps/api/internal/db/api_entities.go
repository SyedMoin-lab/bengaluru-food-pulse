package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Restaurant is one restaurants row.
type Restaurant struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	NameNorm    string    `json:"name_norm"`
	RegionID    *int64    `json:"region_id"`
	RegionName  *string   `json:"region_name"`
	Category    string    `json:"category"`
	Aliases     []string  `json:"aliases"`
	Status      string    `json:"status"`
	MergedInto  *int64    `json:"merged_into"`
	Confidence  float32   `json:"confidence"`
	SourceCount int       `json:"source_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Similarity  *float32  `json:"similarity,omitempty"`
}

const restaurantCols = `r.id, r.name, r.name_norm, r.region_id, rg.name, r.category, r.aliases, r.status, r.merged_into,
	r.confidence, r.source_count, r.created_at, r.updated_at`

func scanRestaurant(row pgx.Row, extra ...any) (Restaurant, error) {
	var r Restaurant
	dst := []any{&r.ID, &r.Name, &r.NameNorm, &r.RegionID, &r.RegionName, &r.Category, &r.Aliases, &r.Status,
		&r.MergedInto, &r.Confidence, &r.SourceCount, &r.CreatedAt, &r.UpdatedAt}
	err := row.Scan(append(dst, extra...)...)
	return r, err
}

// RestaurantFilter selects restaurants for GET /api/restaurants.
type RestaurantFilter struct {
	RegionID      int64  // includes descendants
	Status        string // '' any
	QNorm         string // normalized name query (trigram)
	IncludeMerged bool
	Limit, Offset int
}

// ListRestaurants filters restaurants; with QNorm rows are ordered by
// trigram similarity, otherwise by confidence then id.
func ListRestaurants(ctx context.Context, q DBTX, f RestaurantFilter) ([]Restaurant, error) {
	rows, err := q.Query(ctx, `
		WITH RECURSIVE reg AS (
		    SELECT id FROM regions WHERE id = $1
		    UNION ALL
		    SELECT x.id FROM regions x JOIN reg ON x.parent_id = reg.id
		)
		SELECT `+restaurantCols+`, CASE WHEN $3 = '' THEN NULL ELSE similarity(r.name_norm, $3) END
		FROM restaurants r LEFT JOIN regions rg ON rg.id = r.region_id
		WHERE ($1 = 0 OR r.region_id IN (SELECT id FROM reg))
		  AND ($2 = '' OR r.status = $2)
		  AND ($3 = '' OR r.name_norm % $3 OR r.name_norm LIKE '%' || $3 || '%')
		  AND ($4 OR r.merged_into IS NULL)
		ORDER BY CASE WHEN $3 = '' THEN 0 ELSE similarity(r.name_norm, $3) END DESC, r.confidence DESC, r.id DESC
		LIMIT $5 OFFSET $6`, f.RegionID, f.Status, f.QNorm, f.IncludeMerged, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Restaurant{}
	for rows.Next() {
		var sim *float32
		r, err := scanRestaurant(rows, &sim)
		if err != nil {
			return nil, err
		}
		r.Similarity = sim
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRestaurant loads one restaurant; forUpdate locks the row in a tx.
func GetRestaurant(ctx context.Context, q DBTX, id int64, forUpdate bool) (Restaurant, error) {
	sql := `SELECT ` + restaurantCols + ` FROM restaurants r LEFT JOIN regions rg ON rg.id = r.region_id WHERE r.id = $1`
	if forUpdate {
		sql += ` FOR UPDATE OF r`
	}
	r, err := scanRestaurant(q.QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// SetRestaurantStatus sets approved / rejected.
func SetRestaurantStatus(ctx context.Context, q DBTX, id int64, status string) error {
	tag, err := q.Exec(ctx, `UPDATE restaurants SET status = $2, updated_at = now() WHERE id = $1`, id, status)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// MergeRestaurant moves src into dst inside tx (both rows locked by the
// caller): src.merged_into = dst; src's mentions move to dst (when both have
// a mention of the same item, the higher confidence one is kept); dst's
// aliases gain src's name and aliases. It returns how many mentions moved
// and how many conflicting ones were dropped.
func MergeRestaurant(ctx context.Context, tx pgx.Tx, src, dst Restaurant) (moved, dropped int64, err error) {
	// Conflicts where src is better: drop dst's weaker mention first.
	tag, err := tx.Exec(ctx, `
		DELETE FROM mentions t USING mentions s
		WHERE s.restaurant_id = $1 AND t.restaurant_id = $2 AND t.item_id = s.item_id AND s.confidence > t.confidence`,
		src.ID, dst.ID)
	if err != nil {
		return 0, 0, err
	}
	dropped = tag.RowsAffected()
	// Remaining conflicts: dst is at least as good, drop src's.
	if tag, err = tx.Exec(ctx, `
		DELETE FROM mentions s USING mentions t
		WHERE s.restaurant_id = $1 AND t.restaurant_id = $2 AND t.item_id = s.item_id`, src.ID, dst.ID); err != nil {
		return 0, 0, err
	}
	dropped += tag.RowsAffected()
	if tag, err = tx.Exec(ctx, `UPDATE mentions SET restaurant_id = $2, updated_at = now() WHERE restaurant_id = $1`,
		src.ID, dst.ID); err != nil {
		return 0, 0, err
	}
	moved = tag.RowsAffected()
	if _, err = tx.Exec(ctx, `
		UPDATE restaurants d SET aliases = (
		    SELECT COALESCE(array_agg(a ORDER BY a), '{}') FROM (
		        SELECT DISTINCT a FROM unnest(d.aliases || $2::text[] || ARRAY[$3::text]) a
		        WHERE lower(a) <> lower(d.name) AND btrim(a) <> ''
		    ) x),
		    updated_at = now()
		WHERE d.id = $1`, dst.ID, src.Aliases, src.Name); err != nil {
		return 0, 0, err
	}
	if _, err = tx.Exec(ctx, `UPDATE restaurants SET merged_into = $2, updated_at = now() WHERE id = $1`, src.ID, dst.ID); err != nil {
		return 0, 0, err
	}
	return moved, dropped, nil
}

// MentionFilter selects mentions.
type MentionFilter struct {
	RestaurantID  int64
	ItemID        int64
	Method        string
	ReviewStatus  string
	MinConfidence *float64
	Limit, Offset int
}

// MentionRow is a mention with its restaurant name and item title/url.
type MentionRow struct {
	ID             int64     `json:"id"`
	RestaurantID   int64     `json:"restaurant_id"`
	RestaurantName string    `json:"restaurant_name"`
	ItemID         int64     `json:"item_id"`
	ItemTitle      *string   `json:"item_title"`
	ItemURL        *string   `json:"item_url"`
	ItemPlatform   string    `json:"item_platform"`
	Dishes         []string  `json:"dishes"`
	Sentiment      *string   `json:"sentiment"`
	PriceHint      *string   `json:"price_hint"`
	EvidenceSpan   *string   `json:"evidence_span"`
	Confidence     float32   `json:"confidence"`
	Method         string    `json:"method"`
	Model          *string   `json:"model"`
	PromptSHA256   *string   `json:"prompt_sha256"`
	ReviewStatus   string    `json:"review_status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ListMentions returns mentions, highest confidence first.
func ListMentions(ctx context.Context, q DBTX, f MentionFilter) ([]MentionRow, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	rows, err := q.Query(ctx, `
		SELECT m.id, m.restaurant_id, r.name, m.item_id, i.title, i.url, i.platform, m.dishes, m.sentiment, m.price_hint,
		       m.evidence_span, m.confidence, m.method, m.model, m.prompt_sha256, m.review_status, m.created_at, m.updated_at
		FROM mentions m
		JOIN restaurants r ON r.id = m.restaurant_id
		JOIN items i ON i.id = m.item_id
		WHERE ($1 = 0 OR m.restaurant_id = $1)
		  AND ($2 = 0 OR m.item_id = $2)
		  AND ($3 = '' OR m.method = $3)
		  AND ($4 = '' OR m.review_status = $4)
		  AND ($5::float8 IS NULL OR m.confidence >= $5::float8)
		ORDER BY m.confidence DESC, m.id
		LIMIT $6 OFFSET $7`, f.RestaurantID, f.ItemID, f.Method, f.ReviewStatus, f.MinConfidence, f.Limit, f.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MentionRow{}
	for rows.Next() {
		var m MentionRow
		if err := rows.Scan(&m.ID, &m.RestaurantID, &m.RestaurantName, &m.ItemID, &m.ItemTitle, &m.ItemURL, &m.ItemPlatform,
			&m.Dishes, &m.Sentiment, &m.PriceHint, &m.EvidenceSpan, &m.Confidence, &m.Method, &m.Model, &m.PromptSHA256,
			&m.ReviewStatus, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
