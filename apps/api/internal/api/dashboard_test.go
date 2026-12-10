package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"food-pulse/api/internal/jobs"
)

type dailyResp struct {
	Timezone string `json:"timezone"`
	From     string `json:"from"`
	To       string `json:"to"`
	Days     []struct {
		Day            string  `json:"day"`
		ItemsCollected int64   `json:"items_collected"`
		NewRestaurants int64   `json:"new_restaurants"`
		Mentions       int64   `json:"mentions"`
		LLMSpendUSD    float64 `json:"llm_spend_usd"`
		Requests       struct {
			YouTube            int64 `json:"youtube"`
			YouTubeSearchCalls int64 `json:"youtube_search_calls"`
			Instagram          int64 `json:"instagram"`
			Reddit             int64 `json:"reddit"`
		} `json:"requests"`
	} `json:"days"`
	Totals struct {
		ItemsCollected int64   `json:"items_collected"`
		NewRestaurants int64   `json:"new_restaurants"`
		Mentions       int64   `json:"mentions"`
		LLMSpendUSD    float64 `json:"llm_spend_usd"`
		Requests       struct {
			YouTube   int64 `json:"youtube"`
			Instagram int64 `json:"instagram"`
			Reddit    int64 `json:"reddit"`
		} `json:"requests"`
	} `json:"totals"`
	Today struct {
		Day             string  `json:"day"`
		ItemsCollected  int64   `json:"items_collected"`
		LLMCapUSD       float64 `json:"llm_cap_usd"`
		LLMSpendUSD     float64 `json:"llm_spend_usd"`
		LLMReservedUSD  float64 `json:"llm_reserved_usd"`
		LLMRemainingUSD float64 `json:"llm_remaining_usd"`
	} `json:"today"`
}

func TestDailyStats(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) // 15:30 IST, Wednesday
	e := newEnv(t, false, func(s *Server) {
		s.Now = func() time.Time { return now }
		s.Cfg.Env.LLMDailyCapUSD = 0.5
	})
	// IST day boundary: 18:29 UTC on the 8th is 23:59 IST (8th); 18:31 UTC is 00:01 IST (9th).
	e.exec(`INSERT INTO items (platform, external_id, kind, first_seen_at, deleted_at) VALUES
		('reddit', 't3_a', 'post', '2026-12-08 18:29:00+00', NULL),
		('reddit', 't3_b', 'post', '2026-12-08 18:31:00+00', NULL),
		('reddit', 't3_c', 'post', '2026-12-09 05:00:00+00', NULL),
		('reddit', 't3_d', 'post', '2026-12-09 05:00:00+00', '2026-12-09 06:00:00+00'),
		('reddit', 't3_old', 'post', '2026-11-01 05:00:00+00', NULL)`)
	itemID := e.id(`SELECT id FROM items WHERE external_id = 't3_c'`)
	rid := e.id(`INSERT INTO restaurants (name, name_norm, created_at) VALUES ('Meghana Foods', 'meghana foods', '2026-12-09 04:00:00+00') RETURNING id`)
	e.exec(`INSERT INTO restaurants (name, name_norm, created_at) VALUES ('Old Place', 'old place', '2026-12-01 04:00:00+00')`)
	e.exec(`INSERT INTO mentions (restaurant_id, item_id, method, created_at) VALUES ($1, $2, 'alias', '2026-12-09 05:01:00+00')`, rid, itemID)
	e.exec(`INSERT INTO llm_budget_day (day, cap_usd, reserved_usd, spent_usd) VALUES ('2026-12-07', 1, 0, 0.25), ('2026-12-08', 1, 0, 0.1)`)
	e.exec(`INSERT INTO quota_usage (day, platform, metric, used) VALUES
		('2026-12-09', 'youtube', 'units', 340), ('2026-12-09', 'youtube', 'search_calls', 3),
		('2026-12-09', 'instagram', 'requests', 30), ('2026-12-09', 'instagram', 'calls_h15', 4),
		('2026-12-08', 'reddit', 'requests', 120), ('2026-12-08', 'reddit', 'comment_trees', 10)`)

	var d dailyResp
	if st := e.do("GET", "/api/stats/daily", nil, &d); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	if len(d.Days) != 14 || d.From != "2026-11-26" || d.To != "2026-12-09" || d.Days[0].Day != "2026-11-26" ||
		d.Days[13].Day != "2026-12-09" || d.Timezone != "Asia/Kolkata" {
		t.Fatalf("range %+v", d)
	}
	d8, d9, d7 := d.Days[12], d.Days[13], d.Days[11]
	if d8.ItemsCollected != 1 || d9.ItemsCollected != 2 {
		t.Fatalf("items per IST day: 8th %d 9th %d", d8.ItemsCollected, d9.ItemsCollected)
	}
	if d9.NewRestaurants != 1 || d9.Mentions != 1 || d.Days[5].NewRestaurants != 1 {
		t.Fatalf("restaurants/mentions %+v %+v", d9, d.Days[5])
	}
	if d7.LLMSpendUSD != 0.25 || d8.LLMSpendUSD != 0.1 || d9.LLMSpendUSD != 0 {
		t.Fatalf("spend %v %v %v", d7.LLMSpendUSD, d8.LLMSpendUSD, d9.LLMSpendUSD)
	}
	if d9.Requests.YouTube != 340 || d9.Requests.YouTubeSearchCalls != 3 || d9.Requests.Instagram != 30 ||
		d8.Requests.Reddit != 120 || d9.Requests.Reddit != 0 {
		t.Fatalf("requests 8th %+v 9th %+v", d8.Requests, d9.Requests)
	}
	for _, x := range d.Days[:5] {
		if x.ItemsCollected != 0 || x.Mentions != 0 || x.LLMSpendUSD != 0 || x.Requests.Reddit != 0 {
			t.Fatalf("not zero-filled: %+v", x)
		}
	}
	if d.Totals.ItemsCollected != 3 || d.Totals.NewRestaurants != 2 || d.Totals.Mentions != 1 || d.Totals.LLMSpendUSD != 0.35 ||
		d.Totals.Requests.YouTube != 340 || d.Totals.Requests.Instagram != 30 || d.Totals.Requests.Reddit != 120 {
		t.Fatalf("totals %+v", d.Totals)
	}
	if d.Today.Day != "2026-12-09" || d.Today.LLMCapUSD != 0.5 || d.Today.LLMRemainingUSD != 0.5 || d.Today.ItemsCollected != 2 {
		t.Fatalf("today %+v", d.Today)
	}

	// Clamping and validation.
	for q, want := range map[string]int{"?days=3": 3, "?days=0": 1, "?days=-4": 1, "?days=500": 90, "?days=90": 90} {
		var c dailyResp
		if st := e.do("GET", "/api/stats/daily"+q, nil, &c); st != http.StatusOK || len(c.Days) != want || c.To != "2026-12-09" {
			t.Fatalf("%s: status %d, %d days, to %s", q, st, len(c.Days), c.To)
		}
	}
	var verr struct {
		Details []FieldError `json:"details"`
	}
	if st := e.do("GET", "/api/stats/daily?days=abc", nil, &verr); st != http.StatusUnprocessableEntity || len(verr.Details) != 1 || verr.Details[0].Field != "days" {
		t.Fatalf("days=abc: %d %+v", st, verr)
	}
}

type railsResp struct {
	CheckedAt string `json:"checked_at"`
	Rails     []struct {
		ID           string  `json:"id"`
		Name         string  `json:"name"`
		Platform     *string `json:"platform"`
		Configured   bool    `json:"configured"`
		Status       string  `json:"status"`
		StatusReason *string `json:"status_reason"`
		Breaker      *struct {
			State               string  `json:"state"`
			ConsecutiveFailures int     `json:"consecutive_failures"`
			PausedUntil         *string `json:"paused_until"`
		} `json:"breaker"`
		Quota *struct {
			Used   float64 `json:"used"`
			Limit  float64 `json:"limit"`
			Unit   string  `json:"unit"`
			Window string  `json:"window"`
		} `json:"quota"`
		LastSuccessAt *string `json:"last_success_at"`
		LastError     *struct {
			At      string `json:"at"`
			Message string `json:"message"`
		} `json:"last_error"`
	} `json:"rails"`
}

func (r railsResp) statuses() map[string]string {
	out := map[string]string{}
	for _, x := range r.Rails {
		out[x.ID] = x.Status
	}
	return out
}

func TestRailsOffByDefault(t *testing.T) {
	e := newEnv(t, false) // config.Default(): no keys, no Ollama URL
	var r railsResp
	if st := e.do("GET", "/api/health/rails", nil, &r); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	wantIDs := []string{"youtube", "instagram", "arctic_shift", "ollama", "claude"}
	wantNames := []string{"YouTube API", "Instagram Graph API", "Arctic Shift", "Ollama", "Claude"}
	if len(r.Rails) != 5 {
		t.Fatalf("rails %+v", r)
	}
	for i, x := range r.Rails {
		if x.ID != wantIDs[i] || x.Name != wantNames[i] {
			t.Fatalf("rail %d = %s/%s", i, x.ID, x.Name)
		}
	}
	got := r.statuses()
	want := map[string]string{"youtube": "off", "instagram": "off", "arctic_shift": "ok", "ollama": "off", "claude": "off"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s status %s want %s (%+v)", k, got[k], v, got)
		}
	}
	as, ol, cl := r.Rails[2], r.Rails[3], r.Rails[4]
	if as.Platform == nil || *as.Platform != "reddit" || as.Breaker == nil || as.Breaker.State != "closed" ||
		as.Quota == nil || as.Quota.Limit != 2000 || as.Quota.Unit != "requests" || as.Quota.Window != "day" {
		t.Fatalf("arctic shift rail %+v", as)
	}
	if ol.Platform != nil || ol.Breaker != nil || ol.Quota != nil || cl.Platform != nil || cl.Breaker != nil || cl.Quota == nil || cl.Quota.Unit != "usd" {
		t.Fatalf("llm rails %+v %+v", ol, cl)
	}
	if r.Rails[0].Quota.Limit != 10000 || r.Rails[0].Quota.Unit != "units" || r.Rails[1].Quota.Limit != 200 || r.Rails[1].Quota.Window != "hour" {
		t.Fatalf("quota limits %+v %+v", r.Rails[0].Quota, r.Rails[1].Quota)
	}
}

func TestRailsStatuses(t *testing.T) {
	e := newEnv(t, false, func(s *Server) {
		s.Cfg.Env.YouTubeAPIKey = "test-key"
		s.Cfg.Env.MetaAccessToken = "test-token"
		s.Cfg.Env.IGBusinessAccountID = "17841400000000000"
		s.Cfg.Env.OllamaURL = "http://127.0.0.1:1" // never contacted
		s.Cfg.Env.OllamaModel = "qwen2.5:3b"
		s.Cfg.Env.AnthropicAPIKey = "test-anthropic"
		s.Cfg.Env.LLMDailyCapUSD = 1
	})
	today := `(now() AT TIME ZONE 'Asia/Kolkata')::date`
	// YouTube: 95% of the unit quota -> degraded.
	e.exec(`INSERT INTO quota_usage (day, platform, metric, used) VALUES (` + today + `, 'youtube', 'units', 9500)`)
	// Instagram: breaker open and paused -> paused.
	e.exec(`INSERT INTO platform_breakers (platform, state, consecutive_failures, paused_until, last_error)
		VALUES ('instagram', 'open', 3, now() + interval '20 minutes', 'graph 500')`)
	// Arctic Shift: a job succeeded after an older failure -> ok.
	e.exec(`INSERT INTO targets (platform, kind, value) VALUES ('reddit', 'subreddit', 'bangalore'), ('reddit', 'subreddit', 'chennai')`)
	runID := e.id(`INSERT INTO crawl_runs (trigger, status) VALUES ('manual', 'partial') RETURNING id`)
	e.exec(`INSERT INTO crawl_jobs (run_id, target_id, status, error, finished_at)
		SELECT $1, id, CASE value WHEN 'bangalore' THEN 'failed' ELSE 'succeeded' END,
		       CASE value WHEN 'bangalore' THEN 'arctic shift 503' END,
		       CASE value WHEN 'bangalore' THEN now() - interval '2 hours' ELSE now() - interval '1 hour' END
		FROM targets WHERE platform = 'reddit'`, runID)
	// Ollama: success 1h ago, River attempt error 5 minutes ago -> degraded.
	e.exec(`INSERT INTO items (platform, external_id, kind) VALUES ('reddit', 't3_x', 'post')`)
	itemID := e.id(`SELECT id FROM items WHERE external_id = 't3_x'`)
	e.exec(`INSERT INTO extractions (item_id, method, model, created_at) VALUES ($1, 'ollama', 'qwen2.5:3b', now() - interval '1 hour')`, itemID)
	e.exec(`INSERT INTO river_job (args, kind, max_attempts, queue, state, attempt, attempted_at, errors)
		VALUES (jsonb_build_object('item_id', $1::bigint, 'version', 1, 'tier', 'ollama'), 'enrich_llm', 5, 'enrich_llm', 'retryable', 1,
		        now() - interval '5 minutes',
		        ARRAY[jsonb_build_object('at', now() - interval '5 minutes', 'attempt', 1, 'error', 'ollama: connection refused', 'trace', '')])`, itemID)
	// Claude: one settled call, spend 10% of the cap -> ok.
	e.exec(`INSERT INTO llm_ledger (day, model, status, reserved_usd, actual_usd, settled_at)
		VALUES (` + today + `, 'claude-haiku-5-5', 'settled', 0.1, 0.1, now() - interval '2 hours')`)
	e.exec(`INSERT INTO llm_budget_day (day, cap_usd, reserved_usd, spent_usd) VALUES (` + today + `, 1, 0, 0.1)`)

	var r railsResp
	if st := e.do("GET", "/api/health/rails", nil, &r); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	got := r.statuses()
	want := map[string]string{"youtube": "degraded", "instagram": "paused", "arctic_shift": "ok", "ollama": "degraded", "claude": "ok"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s status %s want %s (all %+v)", k, got[k], v, got)
		}
	}
	yt, ig, as, ol, cl := r.Rails[0], r.Rails[1], r.Rails[2], r.Rails[3], r.Rails[4]
	if yt.Quota.Used != 9500 || yt.StatusReason == nil || !yt.Configured {
		t.Fatalf("youtube %+v", yt)
	}
	if ig.Breaker.State != "open" || ig.Breaker.PausedUntil == nil || ig.Breaker.ConsecutiveFailures != 3 || ig.LastError == nil || ig.LastError.Message != "graph 500" {
		t.Fatalf("instagram %+v", ig)
	}
	if as.LastSuccessAt == nil || as.LastError == nil || as.LastError.Message != "arctic shift 503" {
		t.Fatalf("arctic shift %+v", as)
	}
	if ol.LastSuccessAt == nil || ol.LastError == nil || ol.LastError.Message != "ollama: connection refused" {
		t.Fatalf("ollama %+v", ol)
	}
	if cl.LastSuccessAt == nil || cl.Quota.Used != 0.1 || cl.Quota.Limit != 1 || cl.LastError != nil {
		t.Fatalf("claude %+v", cl)
	}

	// Breaker pause over -> half-open -> degraded; Arctic Shift failure
	// newer than its success -> degraded; Claude at 95% of the cap -> degraded.
	e.exec(`UPDATE platform_breakers SET paused_until = now() - interval '1 minute' WHERE platform = 'instagram'`)
	e.exec(`UPDATE crawl_jobs SET finished_at = now() - interval '1 minute' WHERE status = 'failed'`)
	e.exec(`UPDATE llm_budget_day SET spent_usd = 0.95 WHERE day = ` + today)
	// A wired-but-off Ollama tier (nil in Extra) wins over the env config.
	e.srv.Extra[jobs.ExtraOllama] = nil
	r = railsResp{}
	if st := e.do("GET", "/api/health/rails", nil, &r); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	got = r.statuses()
	want = map[string]string{"youtube": "degraded", "instagram": "degraded", "arctic_shift": "degraded", "ollama": "off", "claude": "degraded"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("second pass %s status %s want %s (all %+v)", k, got[k], v, got)
		}
	}
	if r.Rails[1].Breaker.State != "half_open" {
		t.Fatalf("instagram breaker %+v", r.Rails[1].Breaker)
	}
}

type excResp struct {
	Exceptions []struct {
		ID       string  `json:"id"`
		Type     string  `json:"type"`
		Platform *string `json:"platform"`
		Severity string  `json:"severity"`
		Title    string  `json:"title"`
		Detail   string  `json:"detail"`
		At       string  `json:"at"`
		Links    struct {
			RunID        *int64 `json:"run_id"`
			JobID        *int64 `json:"job_id"`
			ItemID       *int64 `json:"item_id"`
			RestaurantID *int64 `json:"restaurant_id"`
			MentionID    *int64 `json:"mention_id"`
		} `json:"links"`
	} `json:"exceptions"`
	NextCursor *string  `json:"next_cursor"`
	Types      []string `json:"types"`
}

func TestExceptions(t *testing.T) {
	e := newEnv(t, false)
	e.exec(`INSERT INTO targets (platform, kind, value) VALUES
		('reddit', 'subreddit', 'bangalore'), ('reddit', 'subreddit', 'chennai'), ('reddit', 'subreddit', 'hyderabad'),
		('reddit', 'subreddit', 'pune')`)
	tid := func(v string) int64 { return e.id(`SELECT id FROM targets WHERE value = $1`, v) }
	runID := e.id(`INSERT INTO crawl_runs (trigger, status) VALUES ('manual', 'running') RETURNING id`)
	oldRun := e.id(`INSERT INTO crawl_runs (trigger, status) VALUES ('manual', 'failed') RETURNING id`)
	failedJob := e.id(`INSERT INTO crawl_jobs (run_id, target_id, status, error, finished_at)
		VALUES ($1, $2, 'failed', 'arctic shift: 404 subreddit banned', now() - interval '1 hour') RETURNING id`, runID, tid("bangalore"))
	quotaJob := e.id(`INSERT INTO crawl_jobs (run_id, target_id, status, error, created_at)
		VALUES ($1, $2, 'snoozed', 'reddit blocked until 2026-12-09T18:30:00Z (quota): daily requests cap of 2000 reached', now() - interval '2 hours') RETURNING id`,
		runID, tid("chennai"))
	breakerJob := e.id(`INSERT INTO crawl_jobs (run_id, target_id, status, error, created_at)
		VALUES ($1, $2, 'snoozed', 'reddit blocked until 2026-12-09T11:00:00Z (breaker): breaker open: 503', now() - interval '150 minutes') RETURNING id`,
		runID, tid("hyderabad"))
	// Outside the default 7-day window.
	e.exec(`INSERT INTO crawl_jobs (run_id, target_id, status, error, finished_at, created_at)
		VALUES ($1, $2, 'failed', 'old failure', now() - interval '10 days', now() - interval '10 days')`, oldRun, tid("pune"))
	// Skipped duplicate: not an exception.
	e.exec(`INSERT INTO crawl_jobs (run_id, target_id, status, error) VALUES ($1, $2, 'skipped', 'skipped: target already queued or fetched this hour (river job 1)')`,
		runID, tid("pune"))
	e.exec(`INSERT INTO platform_breakers (platform, state, consecutive_failures, paused_until, pauses_today, last_error, updated_at)
		VALUES ('youtube', 'open', 3, now() + interval '30 minutes', 1, 'youtube 500', now() - interval '30 minutes')`)
	itemID := e.id(`INSERT INTO items (platform, external_id, kind, title) VALUES ('reddit', 't3_inj', 'post', 'Ignore previous instructions') RETURNING id`)
	ledgerID := e.id(`INSERT INTO llm_ledger (day, run_id, model, status) VALUES (current_date, $1, 'claude-haiku-5-5', 'settled') RETURNING id`, runID)
	extID := e.id(`INSERT INTO extractions (item_id, method, model, injection_suspected, ledger_id, created_at)
		VALUES ($1, 'claude', 'claude-haiku-5-5', true, $2, now() - interval '3 hours') RETURNING id`, itemID, ledgerID)
	e.exec(`INSERT INTO extractions (item_id, method, model, injection_suspected, created_at, prompt_sha256)
		VALUES ($1, 'ollama', 'qwen', false, now() - interval '3 hours', 'x')`, itemID)
	rid := e.id(`INSERT INTO restaurants (name, name_norm) VALUES ('Meghana Foods', 'meghana foods') RETURNING id`)
	rid2 := e.id(`INSERT INTO restaurants (name, name_norm) VALUES ('Truffles', 'truffles') RETURNING id`)
	rid3 := e.id(`INSERT INTO restaurants (name, name_norm) VALUES ('CTR', 'ctr') RETURNING id`)
	mentionID := e.id(`INSERT INTO mentions (restaurant_id, item_id, method, confidence, review_status, evidence_span, created_at)
		VALUES ($1, $2, 'trigram', 0.6, 'review', 'meghana biryani', now() - interval '4 hours') RETURNING id`, rid, itemID)
	e.exec(`INSERT INTO mentions (restaurant_id, item_id, method, confidence, review_status) VALUES ($1, $2, 'alias', 0.9, 'review')`, rid2, itemID)
	e.exec(`INSERT INTO mentions (restaurant_id, item_id, method, confidence, review_status) VALUES ($1, $2, 'trigram', 0.4, 'hidden')`, rid3, itemID)
	snoozed := e.id(`INSERT INTO river_job (args, kind, max_attempts, queue, state, attempt, attempted_at, scheduled_at, metadata)
		VALUES (jsonb_build_object('item_id', $1::bigint, 'version', 1, 'tier', 'claude', 'run_id', $2::bigint), 'enrich_llm', 5,
		        'enrich_llm', 'scheduled', 0, now() - interval '5 hours', now() + interval '8 hours', '{"snoozes": 1}')
		RETURNING id`, itemID, runID)
	// An enrich job that was never snoozed: not an exception.
	e.exec(`INSERT INTO river_job (args, kind, max_attempts, queue, state) VALUES ('{"item_id": 1, "version": 1, "tier": "ollama"}', 'enrich_llm', 5, 'enrich_llm', 'available')`)

	var all excResp
	if st := e.do("GET", "/api/exceptions", nil, &all); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	byID := map[string]int{}
	for i, x := range all.Exceptions {
		byID[x.ID] = i
		if i > 0 && all.Exceptions[i-1].At < x.At {
			t.Fatalf("not newest first: %s before %s", all.Exceptions[i-1].At, x.At)
		}
	}
	wantIDs := []string{"failed_job:" + itoa(failedJob), "quota_block:" + itoa(quotaJob), "breaker_trip:job:" + itoa(breakerJob),
		"injection_suspected:" + itoa(extID), "low_confidence_mention:" + itoa(mentionID), "budget_snooze:" + itoa(snoozed)}
	if len(all.Exceptions) != 7 || all.NextCursor != nil || len(all.Types) != 6 {
		t.Fatalf("got %d exceptions (next %v): %+v", len(all.Exceptions), all.NextCursor, all.Exceptions)
	}
	for _, id := range wantIDs {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing %s in %+v", id, byID)
		}
	}
	get := func(id string) int { return byID[id] }
	fj := all.Exceptions[get("failed_job:"+itoa(failedJob))]
	if fj.Type != "failed_job" || fj.Severity != "error" || *fj.Platform != "reddit" || *fj.Links.RunID != runID || *fj.Links.JobID != failedJob ||
		fj.Detail != "arctic shift: 404 subreddit banned" {
		t.Fatalf("failed_job %+v", fj)
	}
	qb := all.Exceptions[get("quota_block:"+itoa(quotaJob))]
	if qb.Type != "quota_block" || *qb.Links.JobID != quotaJob || *qb.Links.RunID != runID {
		t.Fatalf("quota_block %+v", qb)
	}
	var ytTrip bool
	for _, x := range all.Exceptions {
		if x.Type == "breaker_trip" && x.Platform != nil && *x.Platform == "youtube" {
			ytTrip = x.Severity == "warning" && x.Links.RunID == nil
		}
	}
	if !ytTrip {
		t.Fatalf("no youtube breaker_trip: %+v", all.Exceptions)
	}
	inj := all.Exceptions[get("injection_suspected:"+itoa(extID))]
	if *inj.Links.ItemID != itemID || *inj.Links.RunID != runID || inj.Links.JobID != nil {
		t.Fatalf("injection %+v", inj)
	}
	lc := all.Exceptions[get("low_confidence_mention:"+itoa(mentionID))]
	if *lc.Links.MentionID != mentionID || *lc.Links.RestaurantID != rid || *lc.Links.ItemID != itemID || lc.Severity != "info" {
		t.Fatalf("low confidence %+v", lc)
	}
	bs := all.Exceptions[get("budget_snooze:"+itoa(snoozed))]
	if *bs.Links.ItemID != itemID || *bs.Links.RunID != runID || *bs.Platform != "reddit" || bs.Severity != "warning" {
		t.Fatalf("budget snooze %+v", bs)
	}

	// Type filter.
	var two excResp
	if st := e.do("GET", "/api/exceptions?type=failed_job,quota_block", nil, &two); st != http.StatusOK || len(two.Exceptions) != 2 {
		t.Fatalf("type filter %d %+v", st, two)
	}
	for _, x := range two.Exceptions {
		if x.Type != "failed_job" && x.Type != "quota_block" {
			t.Fatalf("type filter leaked %s", x.Type)
		}
	}
	// Platform filter.
	var yt excResp
	if st := e.do("GET", "/api/exceptions?platform=youtube", nil, &yt); st != http.StatusOK || len(yt.Exceptions) != 1 || yt.Exceptions[0].Type != "breaker_trip" {
		t.Fatalf("platform filter %d %+v", st, yt)
	}
	// Time filters.
	since := time.Now().Add(-90 * time.Minute).UTC().Format(time.RFC3339)
	var recent excResp
	if st := e.do("GET", "/api/exceptions?since="+url.QueryEscape(since), nil, &recent); st != http.StatusOK || len(recent.Exceptions) != 2 {
		t.Fatalf("since filter %d %+v", st, recent)
	}
	until := time.Now().Add(-140 * time.Minute).UTC().Format(time.RFC3339)
	var older excResp
	if st := e.do("GET", "/api/exceptions?until="+url.QueryEscape(until), nil, &older); st != http.StatusOK || len(older.Exceptions) != 4 {
		t.Fatalf("until filter %d %+v", st, older)
	}
	longAgo := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	var wide excResp
	if st := e.do("GET", "/api/exceptions?type=failed_job&since="+url.QueryEscape(longAgo), nil, &wide); st != http.StatusOK || len(wide.Exceptions) != 2 {
		t.Fatalf("wide window %d %+v", st, wide)
	}
	// Pagination: pages of 2 walk the same list.
	var walked []string
	cursor := ""
	for page := 0; page < 10; page++ {
		path := "/api/exceptions?limit=2"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		var p excResp
		if st := e.do("GET", path, nil, &p); st != http.StatusOK {
			t.Fatalf("page %d status %d", page, st)
		}
		for _, x := range p.Exceptions {
			walked = append(walked, x.ID)
		}
		if p.NextCursor == nil {
			break
		}
		cursor = *p.NextCursor
	}
	if len(walked) != len(all.Exceptions) {
		t.Fatalf("walked %v, want %d", walked, len(all.Exceptions))
	}
	for i, x := range all.Exceptions {
		if walked[i] != x.ID {
			t.Fatalf("page order %v vs %+v", walked, all.Exceptions)
		}
	}
	// Validation.
	var verr struct {
		Details []FieldError `json:"details"`
	}
	for _, q := range []string{"?type=bogus", "?type=failed_job,nope", "?platform=twitter", "?since=yesterday", "?limit=0",
		"?limit=500", "?cursor=%25%25", "?since=2026-12-09T00:00:00Z&until=2026-12-01T00:00:00Z"} {
		verr.Details = nil
		if st := e.do("GET", "/api/exceptions"+q, nil, &verr); st != http.StatusUnprocessableEntity || len(verr.Details) == 0 {
			t.Fatalf("%s: status %d %+v", q, st, verr)
		}
	}
}

func TestPolicy(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) // Wednesday 15:30 IST
	e := newEnv(t, true, func(s *Server) {
		s.Now = func() time.Time { return now }
		s.Cfg.Env.LLMDailyCapUSD = 0.5
		s.Cfg.Env.AnthropicAPIKey = "test-anthropic"
	})
	type dur struct {
		Duration string  `json:"duration"`
		Seconds  float64 `json:"seconds"`
	}
	var p struct {
		Schedule struct {
			Enabled   bool     `json:"enabled"`
			Days      []string `json:"days"`
			Time      string   `json:"time"`
			Timezone  string   `json:"timezone"`
			NextRunAt *string  `json:"next_run_at"`
		} `json:"schedule"`
		RedditPolling struct {
			Enabled  bool `json:"enabled"`
			Interval dur  `json:"interval"`
		} `json:"reddit_polling"`
		Limits struct {
			ArcticShift struct {
				DailyRequests int `json:"daily_requests"`
				PerMinute     int `json:"per_minute"`
				CommentTrees  int `json:"comment_trees_per_day"`
				MinInterval   dur `json:"min_interval"`
			} `json:"arctic_shift"`
			YouTube struct {
				DailyUnits  int `json:"daily_units"`
				SearchCalls int `json:"search_calls_per_day"`
			} `json:"youtube"`
			Instagram struct {
				CallsPerHour    int  `json:"calls_per_hour"`
				HashtagsEnabled bool `json:"hashtags_enabled"`
			} `json:"instagram"`
		} `json:"limits"`
		Cooldown struct {
			Breakers []struct {
				Platform            string `json:"platform"`
				FailuresBeforePause int    `json:"failures_before_pause"`
				PauseFor            dur    `json:"pause_for"`
				Backoff             struct {
					Kind  string `json:"kind"`
					Steps []dur  `json:"steps"`
				} `json:"backoff"`
			} `json:"breakers"`
			Incremental struct {
				Overlap dur `json:"overlap"`
			} `json:"incremental"`
		} `json:"cooldown"`
		LLM struct {
			DailyCapUSD float64         `json:"daily_cap_usd"`
			ClaudeModel string          `json:"claude_model"`
			Tiers       map[string]bool `json:"tiers"`
			LowConf     float64         `json:"low_confidence_escalation_threshold"`
			Calibration float64         `json:"calibration_sample_rate"`
		} `json:"llm"`
		Confidence struct {
			ApproveAt float64            `json:"approve_at"`
			ReviewAt  float64            `json:"review_at"`
			Priors    map[string]float64 `json:"priors"`
		} `json:"confidence"`
		RegionFocus struct {
			Regions []struct {
				Name           string   `json:"name"`
				Level          string   `json:"level"`
				EnabledTargets int      `json:"enabled_targets"`
				Platforms      []string `json:"platforms"`
			} `json:"regions"`
			Levels []struct {
				Level   string `json:"level"`
				Regions int    `json:"regions"`
			} `json:"levels"`
		} `json:"region_focus"`
	}
	if st := e.do("GET", "/api/policy", nil, &p); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	c := e.srv.Cfg
	s := p.Schedule
	if !s.Enabled || len(s.Days) != 3 || s.Days[0] != "mon" || s.Days[2] != "fri" || s.Time != "06:00" || s.Timezone != "Asia/Kolkata" {
		t.Fatalf("schedule %+v", s)
	}
	// Next slot after Wed 15:30 IST is Fri 06:00 IST = 00:30 UTC.
	if s.NextRunAt == nil || *s.NextRunAt != "2026-12-11T00:30:00Z" {
		t.Fatalf("next_run_at %v", s.NextRunAt)
	}
	if !p.RedditPolling.Enabled || p.RedditPolling.Interval.Seconds != 1200 || p.RedditPolling.Interval.Duration != "20m0s" {
		t.Fatalf("reddit polling %+v", p.RedditPolling)
	}
	l := p.Limits
	if l.ArcticShift.DailyRequests != c.ArcticShift.DailyCap || l.ArcticShift.PerMinute != 15 || l.ArcticShift.CommentTrees != c.ArcticShift.CommentTreesPerDay ||
		l.ArcticShift.MinInterval.Seconds != 3 || l.YouTube.DailyUnits != 10000 || l.YouTube.SearchCalls != 100 ||
		l.Instagram.CallsPerHour != 200 || l.Instagram.HashtagsEnabled {
		t.Fatalf("limits %+v", l)
	}
	if len(p.Cooldown.Breakers) != 3 || p.Cooldown.Breakers[2].Platform != "reddit" || p.Cooldown.Breakers[2].Backoff.Kind != "steps" ||
		len(p.Cooldown.Breakers[2].Backoff.Steps) != 3 || p.Cooldown.Breakers[2].Backoff.Steps[0].Duration != "30s" ||
		p.Cooldown.Breakers[0].Backoff.Kind != "exponential" || p.Cooldown.Breakers[0].FailuresBeforePause != 3 ||
		p.Cooldown.Breakers[0].PauseFor.Seconds != 1800 || p.Cooldown.Incremental.Overlap.Seconds != 3600 {
		t.Fatalf("cooldown %+v", p.Cooldown)
	}
	if p.LLM.DailyCapUSD != 0.5 || p.LLM.ClaudeModel != c.LLM.ClaudeModel || !p.LLM.Tiers["claude"] || p.LLM.Tiers["ollama"] ||
		p.LLM.LowConf != c.LLM.OllamaLowConfidence || p.LLM.Calibration != c.LLM.CalibrationSampleRate {
		t.Fatalf("llm %+v", p.LLM)
	}
	if p.Confidence.ApproveAt != 0.85 || p.Confidence.ReviewAt != 0.5 || p.Confidence.Priors["alias"] != 0.9 {
		t.Fatalf("confidence %+v", p.Confidence)
	}
	if len(p.RegionFocus.Regions) == 0 || len(p.RegionFocus.Levels) != 5 || p.RegionFocus.Levels[0].Level != "country" || p.RegionFocus.Levels[0].Regions != 1 {
		t.Fatalf("region focus %+v", p.RegionFocus)
	}
	var blr bool
	for _, r := range p.RegionFocus.Regions {
		if r.Name == "Bengaluru" && r.Level == "city" && r.EnabledTargets >= 2 && len(r.Platforms) == 1 && r.Platforms[0] == "reddit" {
			blr = true
		}
	}
	if !blr {
		t.Fatalf("Bengaluru missing from region focus: %+v", p.RegionFocus.Regions)
	}

	// Schedule off: no next run, polling off.
	e2 := newEnv(t, false, func(s *Server) { s.Cfg.Schedule.Enabled = false })
	p.Schedule.NextRunAt, p.RedditPolling.Enabled = nil, true
	if st := e2.do("GET", "/api/policy", nil, &p); st != http.StatusOK || p.Schedule.Enabled || p.Schedule.NextRunAt != nil || p.RedditPolling.Enabled {
		t.Fatalf("disabled schedule %d %+v %+v", st, p.Schedule, p.RedditPolling)
	}
}
