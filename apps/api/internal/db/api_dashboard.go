package db

import (
	"context"
	"fmt"
	"time"
)

// Dashboard read models: GET /api/stats/daily, /api/health/rails,
// /api/exceptions and the region focus of /api/policy. Read-only.

// DailyRequests is one IST day of quota_usage request-type metrics.
type DailyRequests struct {
	YouTube            int64 `json:"youtube"`              // youtube/units: non-search Data API calls (1 unit each)
	YouTubeSearchCalls int64 `json:"youtube_search_calls"` // youtube/search_calls: search.list calls (own bucket)
	Instagram          int64 `json:"instagram"`            // instagram/requests: Graph API calls
	Reddit             int64 `json:"reddit"`               // reddit/requests: Arctic Shift HTTP requests
}

// DailyStat is one IST calendar day of activity (zero-filled).
type DailyStat struct {
	Day            string        `json:"day"`
	ItemsCollected int64         `json:"items_collected"`
	NewRestaurants int64         `json:"new_restaurants"`
	Mentions       int64         `json:"mentions"`
	LLMSpendUSD    float64       `json:"llm_spend_usd"`
	Requests       DailyRequests `json:"requests"`
	// Budget row values for the "today" convenience block (not serialized
	// per day).
	LLMReservedUSD float64 `json:"-"`
	LLMCapUSD      float64 `json:"-"`
}

// DailyStats returns one row per IST day from..to (both dates as midnight
// UTC, see config.Day), oldest first. tz is the IANA zone the days are cut
// in; defaultCap fills llm_cap for days without an llm_budget_day row.
func DailyStats(ctx context.Context, q DBTX, tz string, from, to time.Time, defaultCap float64) ([]DailyStat, error) {
	rows, err := q.Query(ctx, `
		WITH days AS (
		    SELECT d::date AS day FROM generate_series($1::date, $2::date, interval '1 day') d
		), bounds AS (
		    SELECT ($1::date::timestamp AT TIME ZONE $3) AS lo, (($2::date + 1)::timestamp AT TIME ZONE $3) AS hi
		), it AS (
		    SELECT (i.first_seen_at AT TIME ZONE $3)::date AS day, count(*) AS n
		    FROM items i, bounds b
		    WHERE i.deleted_at IS NULL AND i.first_seen_at >= b.lo AND i.first_seen_at < b.hi
		    GROUP BY 1
		), re AS (
		    SELECT (r.created_at AT TIME ZONE $3)::date AS day, count(*) AS n
		    FROM restaurants r, bounds b
		    WHERE r.created_at >= b.lo AND r.created_at < b.hi
		    GROUP BY 1
		), me AS (
		    SELECT (m.created_at AT TIME ZONE $3)::date AS day, count(*) AS n
		    FROM mentions m, bounds b
		    WHERE m.created_at >= b.lo AND m.created_at < b.hi
		    GROUP BY 1
		), qu AS (
		    SELECT day,
		           COALESCE(sum(used) FILTER (WHERE platform = 'youtube' AND metric = 'units'), 0) AS yt,
		           COALESCE(sum(used) FILTER (WHERE platform = 'youtube' AND metric = 'search_calls'), 0) AS yts,
		           COALESCE(sum(used) FILTER (WHERE platform = 'instagram' AND metric = 'requests'), 0) AS ig,
		           COALESCE(sum(used) FILTER (WHERE platform = 'reddit' AND metric = 'requests'), 0) AS rd
		    FROM quota_usage WHERE day BETWEEN $1::date AND $2::date
		    GROUP BY day
		)
		SELECT to_char(d.day, 'YYYY-MM-DD'), COALESCE(it.n, 0), COALESCE(re.n, 0), COALESCE(me.n, 0),
		       COALESCE(b.spent_usd::float8, 0), COALESCE(b.reserved_usd::float8, 0), COALESCE(b.cap_usd::float8, $4),
		       COALESCE(qu.yt, 0)::bigint, COALESCE(qu.yts, 0)::bigint, COALESCE(qu.ig, 0)::bigint, COALESCE(qu.rd, 0)::bigint
		FROM days d
		LEFT JOIN it ON it.day = d.day
		LEFT JOIN re ON re.day = d.day
		LEFT JOIN me ON me.day = d.day
		LEFT JOIN qu ON qu.day = d.day
		LEFT JOIN llm_budget_day b ON b.day = d.day
		ORDER BY d.day`, from, to, tz, defaultCap)
	if err != nil {
		return nil, fmt.Errorf("daily stats: %w", err)
	}
	defer rows.Close()
	var out []DailyStat
	for rows.Next() {
		var s DailyStat
		if err := rows.Scan(&s.Day, &s.ItemsCollected, &s.NewRestaurants, &s.Mentions, &s.LLMSpendUSD,
			&s.LLMReservedUSD, &s.LLMCapUSD, &s.Requests.YouTube, &s.Requests.YouTubeSearchCalls,
			&s.Requests.Instagram, &s.Requests.Reddit); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RailEvent is a timestamped success or error of one rail.
type RailEvent struct {
	At      time.Time
	Message string
}

// RailActivity is the newest success and the newest error found for a rail.
type RailActivity struct {
	LastSuccess *time.Time
	LastError   *RailEvent
}

func newer(cur *RailEvent, at *time.Time, msg *string) *RailEvent {
	if at == nil {
		return cur
	}
	if cur != nil && !at.After(cur.At) {
		return cur
	}
	m := ""
	if msg != nil {
		m = *msg
	}
	return &RailEvent{At: *at, Message: m}
}

// PlatformActivity reads, per platform, the newest succeeded crawl job
// (finished_at) and the newest failed crawl job (finished_at, error), joined
// to targets for the platform.
func PlatformActivity(ctx context.Context, q DBTX) (map[string]RailActivity, error) {
	rows, err := q.Query(ctx, `
		SELECT p.platform,
		       (SELECT max(j.finished_at) FROM crawl_jobs j JOIN targets t ON t.id = j.target_id
		        WHERE t.platform = p.platform AND j.status = 'succeeded'),
		       f.at, f.error
		FROM unnest(ARRAY['youtube','instagram','reddit']) AS p(platform)
		LEFT JOIN LATERAL (
		    SELECT COALESCE(j.finished_at, j.started_at, j.created_at) AS at, COALESCE(j.error, 'job failed') AS error
		    FROM crawl_jobs j JOIN targets t ON t.id = j.target_id
		    WHERE t.platform = p.platform AND j.status = 'failed'
		    ORDER BY 1 DESC, j.id DESC LIMIT 1
		) f ON true`)
	if err != nil {
		return nil, fmt.Errorf("platform activity: %w", err)
	}
	defer rows.Close()
	out := map[string]RailActivity{}
	for rows.Next() {
		var p string
		var a RailActivity
		var at *time.Time
		var msg *string
		if err := rows.Scan(&p, &a.LastSuccess, &at, &msg); err != nil {
			return nil, err
		}
		a.LastError = newer(nil, at, msg)
		out[p] = a
	}
	return out, rows.Err()
}

// OllamaActivity: success = newest ollama extraction without invalid_output;
// errors = newest ollama extraction with invalid_output and the newest
// attempt error of an enrich_llm River job with tier "ollama".
func OllamaActivity(ctx context.Context, q DBTX) (RailActivity, error) {
	var a RailActivity
	var invAt, jobAt *time.Time
	var invMsg, jobMsg *string
	err := q.QueryRow(ctx, `
		SELECT (SELECT max(created_at) FROM extractions WHERE method = 'ollama' AND NOT (output ? 'invalid_output')),
		       inv.created_at, inv.msg, rj.at, rj.msg
		FROM (SELECT 1) one
		LEFT JOIN LATERAL (
		    SELECT created_at, 'invalid output: ' || (output->>'invalid_output') AS msg FROM extractions
		    WHERE method = 'ollama' AND output ? 'invalid_output' ORDER BY created_at DESC, id DESC LIMIT 1
		) inv ON true
		LEFT JOIN LATERAL (
		    SELECT (e->>'at')::timestamptz AS at, e->>'error' AS msg
		    FROM river_job j, LATERAL (SELECT j.errors[cardinality(j.errors)] AS e) last
		    WHERE j.kind = 'enrich_llm' AND j.args->>'tier' = 'ollama' AND cardinality(j.errors) > 0
		    ORDER BY 1 DESC NULLS LAST LIMIT 1
		) rj ON true`).Scan(&a.LastSuccess, &invAt, &invMsg, &jobAt, &jobMsg)
	if err != nil {
		return a, fmt.Errorf("ollama activity: %w", err)
	}
	a.LastError = newer(newer(nil, invAt, invMsg), jobAt, jobMsg)
	return a, nil
}

// ClaudeActivity: success = newest settled llm_ledger row (settled_at);
// errors = newest released ledger row with an error (the provider call
// failed; spend-limit errors land here) and the newest claude extraction
// with invalid_output.
func ClaudeActivity(ctx context.Context, q DBTX) (RailActivity, error) {
	var a RailActivity
	var relAt, invAt *time.Time
	var relMsg, invMsg *string
	err := q.QueryRow(ctx, `
		SELECT (SELECT max(COALESCE(settled_at, created_at)) FROM llm_ledger WHERE status = 'settled'),
		       rel.at, rel.msg, inv.created_at, inv.msg
		FROM (SELECT 1) one
		LEFT JOIN LATERAL (
		    SELECT COALESCE(settled_at, created_at) AS at, error AS msg FROM llm_ledger
		    WHERE status = 'released' AND error IS NOT NULL ORDER BY 1 DESC, id DESC LIMIT 1
		) rel ON true
		LEFT JOIN LATERAL (
		    SELECT created_at, 'invalid output: ' || (output->>'invalid_output') AS msg FROM extractions
		    WHERE method = 'claude' AND output ? 'invalid_output' ORDER BY created_at DESC, id DESC LIMIT 1
		) inv ON true`).Scan(&a.LastSuccess, &relAt, &relMsg, &invAt, &invMsg)
	if err != nil {
		return a, fmt.Errorf("claude activity: %w", err)
	}
	a.LastError = newer(newer(nil, relAt, relMsg), invAt, invMsg)
	return a, nil
}

// Exception type names (GET /api/exceptions?type=).
const (
	ExcFailedJob            = "failed_job"
	ExcBreakerTrip          = "breaker_trip"
	ExcQuotaBlock           = "quota_block"
	ExcInjectionSuspected   = "injection_suspected"
	ExcLowConfidenceMention = "low_confidence_mention"
	ExcBudgetSnooze         = "budget_snooze"
)

// ExceptionTypes lists every exception type in documentation order.
var ExceptionTypes = []string{ExcFailedJob, ExcBreakerTrip, ExcQuotaBlock, ExcInjectionSuspected,
	ExcLowConfidenceMention, ExcBudgetSnooze}

// ExceptionLinks point at the rows the UI can open. JobID is always a
// crawl_jobs id (open it via /api/runs/{run_id}/jobs).
type ExceptionLinks struct {
	RunID        *int64 `json:"run_id"`
	JobID        *int64 `json:"job_id"`
	ItemID       *int64 `json:"item_id"`
	RestaurantID *int64 `json:"restaurant_id"`
	MentionID    *int64 `json:"mention_id"`
}

// Exception is one row of the exceptions feed.
type Exception struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Platform *string        `json:"platform"`
	Severity string         `json:"severity"`
	Title    string         `json:"title"`
	Detail   string         `json:"detail"`
	At       time.Time      `json:"at"`
	Links    ExceptionLinks `json:"links"`
}

// ExceptionCursor is the keyset position (at DESC, id DESC) after a page.
type ExceptionCursor struct {
	At time.Time `json:"a"`
	ID string    `json:"i"`
}

// ExceptionFilter selects exceptions. Types must be non-empty.
type ExceptionFilter struct {
	Types           []string
	Platform        string // "" = any
	Since, Until    time.Time
	After           *ExceptionCursor
	Limit           int
	ApproveAt       float64 // mentions below this with review_status 'review' are low confidence
	MaxDetailLength int
}

// exceptionsSQL unions one branch per type; each branch is skipped unless
// its type is in $1. The outer query filters, orders and pages.
const exceptionsSQL = `
WITH ex AS (
    -- failed_job: crawl_jobs that ended failed.
    SELECT 'failed_job:' || j.id AS id, 'failed_job' AS type, t.platform, 'error' AS severity,
           format('Fetch failed: %s %s %s', t.platform, t.kind, t.value) AS title,
           COALESCE(j.error, 'job failed') AS detail,
           COALESCE(j.finished_at, j.started_at, j.created_at) AS at,
           j.run_id, j.id AS job_id, NULL::bigint AS item_id, NULL::bigint AS restaurant_id, NULL::bigint AS mention_id
    FROM crawl_jobs j JOIN targets t ON t.id = j.target_id
    WHERE 'failed_job' = ANY($1) AND j.status = 'failed'

    UNION ALL
    -- breaker_trip (current): a stored breaker that is open or stopped.
    SELECT 'breaker_trip:' || b.platform || ':' || floor(extract(epoch FROM b.updated_at))::bigint,
           'breaker_trip', b.platform,
           CASE WHEN b.state = 'stopped' THEN 'error' ELSE 'warning' END,
           format('%s breaker %s', b.platform, b.state),
           format('state %s, paused until %s, %s consecutive failures, %s pauses today; last error: %s',
                  b.state, COALESCE(to_char(b.paused_until AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), 'n/a'),
                  b.consecutive_failures, b.pauses_today, COALESCE(b.last_error, 'none')),
           b.updated_at, NULL::bigint, NULL::bigint, NULL::bigint, NULL::bigint, NULL::bigint
    FROM platform_breakers b
    WHERE 'breaker_trip' = ANY($1) AND b.state IN ('open', 'stopped')

    UNION ALL
    -- breaker_trip (recorded): crawl jobs held by an open breaker.
    SELECT 'breaker_trip:job:' || j.id, 'breaker_trip', t.platform, 'warning',
           format('Fetch held by %s breaker: %s %s', t.platform, t.kind, t.value),
           j.error, COALESCE(j.finished_at, j.started_at, j.created_at),
           j.run_id, j.id, NULL::bigint, NULL::bigint, NULL::bigint
    FROM crawl_jobs j JOIN targets t ON t.id = j.target_id
    WHERE 'breaker_trip' = ANY($1) AND j.error LIKE '% blocked until % (breaker): %'

    UNION ALL
    -- quota_block: crawl jobs refused by a daily/hourly cap (ratelimit.BlockedError kind quota).
    SELECT 'quota_block:' || j.id, 'quota_block', t.platform, 'warning',
           format('Fetch blocked by %s quota: %s %s', t.platform, t.kind, t.value),
           j.error, COALESCE(j.finished_at, j.started_at, j.created_at),
           j.run_id, j.id, NULL::bigint, NULL::bigint, NULL::bigint
    FROM crawl_jobs j JOIN targets t ON t.id = j.target_id
    WHERE 'quota_block' = ANY($1) AND j.error LIKE '% blocked until % (quota): %'

    UNION ALL
    -- injection_suspected: extractions flagged by the prompt-injection check.
    SELECT 'injection_suspected:' || e.id, 'injection_suspected', i.platform, 'warning',
           format('Prompt injection suspected in %s %s', i.platform, i.kind),
           format('%s extraction (model %s) of item %s: %s', e.method, COALESCE(e.model, 'n/a'), i.id,
                  left(COALESCE(NULLIF(i.title, ''), i.body_text, ''), 200)),
           e.created_at, l.run_id, NULL::bigint, e.item_id, NULL::bigint, NULL::bigint
    FROM extractions e JOIN items i ON i.id = e.item_id
    LEFT JOIN llm_ledger l ON l.id = e.ledger_id
    WHERE 'injection_suspected' = ANY($1) AND e.injection_suspected

    UNION ALL
    -- low_confidence_mention: mentions waiting for review below the approve threshold.
    SELECT 'low_confidence_mention:' || m.id, 'low_confidence_mention', i.platform, 'info',
           format('Low-confidence mention: %s', r.name),
           format('confidence %s (method %s, approve at %s); evidence: %s', round(m.confidence::numeric, 2), m.method,
                  $7::float8, left(COALESCE(m.evidence_span, ''), 200)),
           m.created_at, NULL::bigint, NULL::bigint, m.item_id, m.restaurant_id, m.id
    FROM mentions m JOIN items i ON i.id = m.item_id JOIN restaurants r ON r.id = m.restaurant_id
    WHERE 'low_confidence_mention' = ANY($1) AND m.review_status = 'review' AND m.confidence < $7::float8

    UNION ALL
    -- budget_snooze: enrich_llm River jobs snoozed (the only snooze reason of
    -- that worker is llm.ErrBudgetExhausted). River stores only a count in
    -- metadata.snoozes; "at" is the job's latest attempt start.
    SELECT 'budget_snooze:' || j.id, 'budget_snooze', i.platform,
           CASE WHEN j.state = 'scheduled' THEN 'warning' ELSE 'info' END,
           format('LLM budget snooze: %s tier, item %s', COALESCE(j.args->>'tier', '?'), COALESCE(j.args->>'item_id', '?')),
           format('enrich_llm job %s snoozed %s time(s) for the daily LLM budget; state %s, scheduled for %s',
                  j.id, j.metadata->>'snoozes', j.state,
                  to_char(j.scheduled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')),
           COALESCE(j.attempted_at, j.created_at),
           NULLIF(j.args->>'run_id', '')::bigint, NULL::bigint, i.id, NULL::bigint, NULL::bigint
    FROM river_job j LEFT JOIN items i ON i.id = NULLIF(j.args->>'item_id', '')::bigint
    WHERE 'budget_snooze' = ANY($1) AND j.kind = 'enrich_llm'
      AND COALESCE((j.metadata->>'snoozes')::int, 0) > 0
)
SELECT id, type, platform, severity, title, left(detail, $8), at, run_id, job_id, item_id, restaurant_id, mention_id
FROM ex
WHERE ($2 = '' OR platform = $2)
  AND at >= $3 AND at <= $4
  AND (NOT $5 OR at < $6 OR (at = $6 AND id COLLATE "C" < $9 COLLATE "C"))
ORDER BY at DESC, id COLLATE "C" DESC
LIMIT $10`

// ListExceptions returns up to f.Limit exceptions newest first and the
// cursor for the next page (nil on the last page).
func ListExceptions(ctx context.Context, q DBTX, f ExceptionFilter) ([]Exception, *ExceptionCursor, error) {
	if f.MaxDetailLength <= 0 {
		f.MaxDetailLength = 1000
	}
	var cAt time.Time
	var cID string
	if f.After != nil {
		cAt, cID = f.After.At, f.After.ID
	}
	rows, err := q.Query(ctx, exceptionsSQL, f.Types, f.Platform, f.Since, f.Until, f.After != nil, cAt,
		f.ApproveAt, f.MaxDetailLength, cID, f.Limit+1)
	if err != nil {
		return nil, nil, fmt.Errorf("list exceptions: %w", err)
	}
	defer rows.Close()
	out := []Exception{}
	for rows.Next() {
		var e Exception
		if err := rows.Scan(&e.ID, &e.Type, &e.Platform, &e.Severity, &e.Title, &e.Detail, &e.At,
			&e.Links.RunID, &e.Links.JobID, &e.Links.ItemID, &e.Links.RestaurantID, &e.Links.MentionID); err != nil {
			return nil, nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *ExceptionCursor
	if len(out) > f.Limit {
		out = out[:f.Limit]
		last := out[len(out)-1]
		next = &ExceptionCursor{At: last.At, ID: last.ID}
	}
	return out, next, nil
}

// FocusRegion is a region referenced by at least one enabled target.
type FocusRegion struct {
	ID             int64    `json:"id"`
	Name           string   `json:"name"`
	Level          string   `json:"level"`
	ParentID       *int64   `json:"parent_id"`
	ParentName     *string  `json:"parent_name"`
	EnabledTargets int      `json:"enabled_targets"`
	Platforms      []string `json:"platforms"`
}

// RegionLevelCount is how many regions exist at a level.
type RegionLevelCount struct {
	Level   string `json:"level"`
	Regions int    `json:"regions"`
}

// RegionFocus reads the regions of enabled targets, the number of enabled
// targets without a region, and region counts per level (country..locality).
func RegionFocus(ctx context.Context, q DBTX) ([]FocusRegion, int, []RegionLevelCount, error) {
	rows, err := q.Query(ctx, `
		SELECT r.id, r.name, r.level, r.parent_id, p.name, count(t.id)::int,
		       array_agg(DISTINCT t.platform ORDER BY t.platform)
		FROM targets t JOIN regions r ON r.id = t.region_id
		LEFT JOIN regions p ON p.id = r.parent_id
		WHERE t.enabled
		GROUP BY r.id, p.name
		ORDER BY count(t.id) DESC, r.name`)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("region focus: %w", err)
	}
	regions := []FocusRegion{}
	for rows.Next() {
		var f FocusRegion
		if err := rows.Scan(&f.ID, &f.Name, &f.Level, &f.ParentID, &f.ParentName, &f.EnabledTargets, &f.Platforms); err != nil {
			rows.Close()
			return nil, 0, nil, err
		}
		regions = append(regions, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, nil, err
	}
	var noRegion int
	if err := q.QueryRow(ctx, `SELECT count(*)::int FROM targets WHERE enabled AND region_id IS NULL`).Scan(&noRegion); err != nil {
		return nil, 0, nil, err
	}
	lrows, err := q.Query(ctx, `
		SELECT l.level, count(r.id)::int
		FROM unnest(ARRAY['country','state','district','city','locality']) WITH ORDINALITY AS l(level, ord)
		LEFT JOIN regions r ON r.level = l.level
		GROUP BY l.level, l.ord ORDER BY l.ord`)
	if err != nil {
		return nil, 0, nil, err
	}
	defer lrows.Close()
	levels := []RegionLevelCount{}
	for lrows.Next() {
		var l RegionLevelCount
		if err := lrows.Scan(&l.Level, &l.Regions); err != nil {
			return nil, 0, nil, err
		}
		levels = append(levels, l)
	}
	return regions, noRegion, levels, lrows.Err()
}
