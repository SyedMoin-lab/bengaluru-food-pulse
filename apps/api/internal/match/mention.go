package match

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/geo"
)

// MentionInput is one restaurant found in one item by one method.
type MentionInput struct {
	RestaurantID int64
	ItemID       int64
	Method       string // manual | alias | claude | trigram
	Model        string // LLM model id ("" for rules and manual)
	PromptSHA256 string // "" for manual
	Similarity   float64
	Agreement    bool // the caller knows another method found the same restaurant
	Dishes       []string
	Sentiment    string // positive | mixed | negative | ""
	PriceHint    string
	EvidenceSpan string

	// The item's region decision (items.region_id/region_strength).
	ItemRegionID       int64
	ItemRegionStrength float64
	// ItemRootID is COALESCE(duplicate_of, id) of the item (0 = ItemID), so
	// copies of one post count as one source.
	ItemRootID int64
}

// MentionResult reports what UpsertMention computed and stored.
type MentionResult struct {
	MentionID        int64    `json:"mention_id"`
	Evidence         Evidence `json:"evidence"`
	Confidence       float64  `json:"confidence"`        // this input's confidence
	StoredConfidence float64  `json:"stored_confidence"` // the row's (best) confidence
	ReviewStatus     string   `json:"review_status"`     // the row's status
	RestaurantStatus string   `json:"restaurant_status"`
	Changed          bool     `json:"changed"` // the mention row was inserted or updated
}

type mentionRow struct {
	id           int64
	confidence   float64
	method       string
	model        *string
	promptSHA    *string
	dishes       []string
	sentiment    *string
	priceHint    *string
	evidence     *string
	reviewStatus string
}

const confEpsilon = 1e-5

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func eqPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// UpsertMention computes the confidence of a mention and stores it on the
// unique (restaurant_id, item_id) row:
//
//   - confidence keeps the best value seen; method, model, prompt_sha256,
//     evidence_span, sentiment and price_hint come from the better input
//     (missing values are filled from the other); dishes are the sorted union;
//   - review_status follows Route(best confidence) but never moves down
//     (a human approval is never undone) and 'rejected' is never changed;
//     a new mention of a rejected restaurant starts 'hidden';
//   - agreement is set when the caller says so or when the stored mention
//     came from a different method;
//   - the restaurant's source_count and confidence are recomputed and a
//     candidate is promoted to approved once a mention reaches approve_at
//     (a rejected restaurant is never un-rejected).
//
// An identical second call changes nothing (no write, updated_at kept).
// Callers that write several mentions in one transaction should do so in
// restaurant-id order to keep row locks ordered.
func UpsertMention(ctx context.Context, q db.DBTX, c config.Confidence, g *geo.Gazetteer, in MentionInput) (MentionResult, error) {
	var res MentionResult
	root := in.ItemRootID
	if root == 0 {
		root = in.ItemID
	}
	var restRegion int64
	var restStatus string
	err := q.QueryRow(ctx, `SELECT COALESCE(region_id, 0), status FROM restaurants WHERE id = $1`, in.RestaurantID).
		Scan(&restRegion, &restStatus)
	if err != nil {
		return res, fmt.Errorf("load restaurant %d: %w", in.RestaurantID, err)
	}
	var others int
	err = q.QueryRow(ctx, `
		SELECT count(DISTINCT COALESCE(i.duplicate_of, i.id)) FILTER (WHERE COALESCE(i.duplicate_of, i.id) <> $3)
		FROM mentions m JOIN items i ON i.id = m.item_id
		WHERE m.restaurant_id = $1 AND m.item_id <> $2 AND m.review_status <> 'rejected' AND i.deleted_at IS NULL`,
		in.RestaurantID, in.ItemID, root).Scan(&others)
	if err != nil {
		return res, fmt.Errorf("source count: %w", err)
	}
	old, found, err := lockMention(ctx, q, in.RestaurantID, in.ItemID)
	if err != nil {
		return res, err
	}

	ev := Evidence{
		Method:         in.Method,
		Similarity:     math.Min(1, math.Max(0, in.Similarity)),
		RegionEvidence: round4(RegionEvidence(g, in.ItemRegionID, in.ItemRegionStrength, restRegion)),
		SourceCount:    others + 1,
		Agreement:      in.Agreement || (found && old.method != in.Method),
	}
	conf := Confidence(c, ev)
	res.Evidence, res.Confidence = ev, conf

	dishes := unionSorted(in.Dishes)
	next := mentionRow{
		confidence: conf, method: in.Method, model: nullable(in.Model), promptSHA: nullable(in.PromptSHA256),
		dishes: dishes, sentiment: nullable(in.Sentiment), priceHint: nullable(in.PriceHint),
		evidence: nullable(in.EvidenceSpan), reviewStatus: Route(c, conf),
	}
	if restStatus == StatusRejected {
		next.reviewStatus = StatusHidden
	}
	if found {
		next = mergeMention(c, old, next, restStatus == StatusRejected)
	}
	res.StoredConfidence, res.ReviewStatus = next.confidence, next.reviewStatus

	switch {
	case !found:
		err = q.QueryRow(ctx, `
			INSERT INTO mentions (restaurant_id, item_id, dishes, sentiment, price_hint, evidence_span, confidence,
			                      method, model, prompt_sha256, review_status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			RETURNING id`,
			in.RestaurantID, in.ItemID, next.dishes, next.sentiment, next.priceHint, next.evidence, next.confidence,
			next.method, next.model, next.promptSHA, next.reviewStatus).Scan(&res.MentionID)
		if err != nil {
			return res, fmt.Errorf("insert mention: %w", err)
		}
		res.Changed = true
	case !sameMention(old, next):
		res.MentionID = old.id
		_, err = q.Exec(ctx, `
			UPDATE mentions SET dishes = $2, sentiment = $3, price_hint = $4, evidence_span = $5, confidence = $6,
			       method = $7, model = $8, prompt_sha256 = $9, review_status = $10, updated_at = now()
			WHERE id = $1`,
			old.id, next.dishes, next.sentiment, next.priceHint, next.evidence, next.confidence, next.method,
			next.model, next.promptSHA, next.reviewStatus)
		if err != nil {
			return res, fmt.Errorf("update mention: %w", err)
		}
		res.Changed = true
	default:
		res.MentionID = old.id
	}
	res.RestaurantStatus, err = RefreshRestaurant(ctx, q, c, in.RestaurantID)
	return res, err
}

// lockMention reads the existing mention FOR UPDATE.
func lockMention(ctx context.Context, q db.DBTX, restaurantID, itemID int64) (mentionRow, bool, error) {
	var m mentionRow
	err := q.QueryRow(ctx, `
		SELECT id, confidence::float8, method, model, prompt_sha256, dishes, sentiment, price_hint, evidence_span, review_status
		FROM mentions WHERE restaurant_id = $1 AND item_id = $2 FOR UPDATE`, restaurantID, itemID).
		Scan(&m.id, &m.confidence, &m.method, &m.model, &m.promptSHA, &m.dishes, &m.sentiment, &m.priceHint,
			&m.evidence, &m.reviewStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	if err != nil {
		return m, false, fmt.Errorf("load mention: %w", err)
	}
	m.confidence = round4(m.confidence)
	return m, true, nil
}

func pick(better bool, a, b *string) *string {
	if better {
		if a != nil {
			return a
		}
		return b
	}
	if b != nil {
		return b
	}
	return a
}

// mergeMention combines the stored row (old) with a new input (next). For a
// rejected restaurant the stored review status is kept as it is.
func mergeMention(c config.Confidence, old, next mentionRow, restaurantRejected bool) mentionRow {
	m := old
	newBetter := next.confidence > old.confidence+confEpsilon
	if newBetter {
		m.confidence, m.method, m.model, m.promptSHA = next.confidence, next.method, next.model, next.promptSHA
	}
	m.evidence = pick(newBetter, next.evidence, old.evidence)
	m.sentiment = pick(newBetter, next.sentiment, old.sentiment)
	m.priceHint = pick(newBetter, next.priceHint, old.priceHint)
	m.dishes = unionSorted(old.dishes, next.dishes)
	if old.reviewStatus != StatusRejected && !restaurantRejected {
		if routed := Route(c, m.confidence); statusRank(routed) > statusRank(old.reviewStatus) {
			m.reviewStatus = routed
		}
	}
	return m
}

func sameMention(a, b mentionRow) bool {
	return math.Abs(a.confidence-b.confidence) <= confEpsilon && a.method == b.method && eqPtr(a.model, b.model) &&
		eqPtr(a.promptSHA, b.promptSHA) && eqStrings(a.dishes, b.dishes) && eqPtr(a.sentiment, b.sentiment) &&
		eqPtr(a.priceHint, b.priceHint) && eqPtr(a.evidence, b.evidence) && a.reviewStatus == b.reviewStatus
}

// RefreshRestaurant recomputes a restaurant's source_count (distinct items,
// duplicates counted once, rejected mentions and deleted items excluded) and
// confidence (best mention), and promotes a candidate to approved when a
// mention reached approve_at. It returns the restaurant's status. A row
// whose values do not change is not written.
func RefreshRestaurant(ctx context.Context, q db.DBTX, c config.Confidence, restaurantID int64) (string, error) {
	_, err := q.Exec(ctx, `
		WITH s AS (
		    SELECT count(DISTINCT COALESCE(i.duplicate_of, i.id))::int AS cnt,
		           COALESCE(max(m.confidence), 0)::real AS maxc,
		           COALESCE(bool_or(m.confidence >= $2::real), false) AS reach
		    FROM mentions m JOIN items i ON i.id = m.item_id
		    WHERE m.restaurant_id = $1 AND m.review_status <> 'rejected' AND i.deleted_at IS NULL
		)
		UPDATE restaurants r SET
		    source_count = s.cnt,
		    confidence   = s.maxc,
		    status       = CASE WHEN r.status = 'candidate' AND s.reach THEN 'approved' ELSE r.status END,
		    updated_at   = now()
		FROM s
		WHERE r.id = $1
		  AND (r.source_count, r.confidence, r.status) IS DISTINCT FROM
		      (s.cnt, s.maxc, CASE WHEN r.status = 'candidate' AND s.reach THEN 'approved' ELSE r.status END)`,
		restaurantID, c.ApproveAt)
	if err != nil {
		return "", fmt.Errorf("refresh restaurant %d: %w", restaurantID, err)
	}
	var status string
	if err := q.QueryRow(ctx, `SELECT status FROM restaurants WHERE id = $1`, restaurantID).Scan(&status); err != nil {
		return "", fmt.Errorf("restaurant status %d: %w", restaurantID, err)
	}
	return status, nil
}

// DeleteStaleRuleMentions removes rule-based (alias/trigram) mentions of an
// item whose restaurant is not in keep, i.e. no longer found in the current
// version of the text. Approved and rejected mentions are kept: they may
// carry a human decision. It returns the affected restaurant ids (sorted)
// so their counts can be refreshed.
func DeleteStaleRuleMentions(ctx context.Context, q db.DBTX, itemID int64, keep []int64) ([]int64, error) {
	if keep == nil {
		keep = []int64{}
	}
	rows, err := q.Query(ctx, `
		DELETE FROM mentions
		WHERE item_id = $1 AND method IN ('alias', 'trigram') AND review_status IN ('hidden', 'review')
		  AND NOT (restaurant_id = ANY($2))
		RETURNING restaurant_id`, itemID, keep)
	if err != nil {
		return nil, fmt.Errorf("delete stale mentions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

// RestaurantsMentionedBy returns the distinct restaurants (sorted) with a
// mention in any of the items. The process job refreshes them when the
// items' duplicate roots change.
func RestaurantsMentionedBy(ctx context.Context, q db.DBTX, itemIDs []int64) ([]int64, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT restaurant_id FROM mentions WHERE item_id = ANY($1) ORDER BY 1`, itemIDs)
	if err != nil {
		return nil, fmt.Errorf("restaurants mentioned by items: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
