package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/jobs"
	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/model"
	"food-pulse/api/internal/ratelimit"
)

// Dashboard endpoints: daily stats, rail health, exceptions feed, policy.
// All read-only; nothing here contacts a network service.

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// ---------------------------------------------------------------- GET /api/stats/daily

type dailyTotals struct {
	ItemsCollected int64            `json:"items_collected"`
	NewRestaurants int64            `json:"new_restaurants"`
	Mentions       int64            `json:"mentions"`
	LLMSpendUSD    float64          `json:"llm_spend_usd"`
	Requests       db.DailyRequests `json:"requests"`
}

type dailyToday struct {
	db.DailyStat
	LLMReservedUSD  float64 `json:"llm_reserved_usd"`
	LLMCapUSD       float64 `json:"llm_cap_usd"`
	LLMRemainingUSD float64 `json:"llm_remaining_usd"`
}

// GET /api/stats/daily?days=14
func (s *Server) handleDailyStats(w http.ResponseWriter, r *http.Request) {
	n := 14
	if v := r.URL.Query().Get("days"); v != "" {
		x, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			writeValidation(w, []FieldError{{"days", "must be an integer"}})
			return
		}
		n = min(max(x, 1), 90)
	}
	today := s.Cfg.Day(s.now())
	from := today.AddDate(0, 0, -(n - 1))
	days, err := db.DailyStats(r.Context(), s.Pool, s.Cfg.Location().String(), from, today, s.Cfg.Env.LLMDailyCapUSD)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	var tot dailyTotals
	for _, d := range days {
		tot.ItemsCollected += d.ItemsCollected
		tot.NewRestaurants += d.NewRestaurants
		tot.Mentions += d.Mentions
		tot.LLMSpendUSD += d.LLMSpendUSD
		tot.Requests.YouTube += d.Requests.YouTube
		tot.Requests.YouTubeSearchCalls += d.Requests.YouTubeSearchCalls
		tot.Requests.Instagram += d.Requests.Instagram
		tot.Requests.Reddit += d.Requests.Reddit
	}
	tot.LLMSpendUSD = round6(tot.LLMSpendUSD)
	last := days[len(days)-1]
	writeJSON(w, http.StatusOK, map[string]any{
		"timezone": s.Cfg.Location().String(),
		"from":     days[0].Day,
		"to":       last.Day,
		"days":     days,
		"totals":   tot,
		"today": dailyToday{DailyStat: last, LLMReservedUSD: last.LLMReservedUSD, LLMCapUSD: last.LLMCapUSD,
			LLMRemainingUSD: round6(max(0, last.LLMCapUSD-last.LLMReservedUSD-last.LLMSpendUSD))},
	})
}

// ---------------------------------------------------------------- GET /api/health/rails

// Rail statuses.
const (
	RailOK       = "ok"
	RailDegraded = "degraded"
	RailPaused   = "paused"
	RailOff      = "off"
)

type railBreaker struct {
	State               string     `json:"state"` // effective: closed | open | half_open | stopped
	ConsecutiveFailures int        `json:"consecutive_failures"`
	PausedUntil         *time.Time `json:"paused_until"`
	BlockedUntil        *time.Time `json:"blocked_until"` // effective hold end (pause, 429 hold, backoff step), null when not held
}

type railQuota struct {
	Used   float64 `json:"used"`
	Limit  float64 `json:"limit"`
	Unit   string  `json:"unit"`   // units | calls | requests | usd
	Window string  `json:"window"` // day | hour
}

type railError struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

type rail struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Platform      *string      `json:"platform"`
	Configured    bool         `json:"configured"`
	Status        string       `json:"status"`
	StatusReason  *string      `json:"status_reason"`
	Breaker       *railBreaker `json:"breaker"`
	Quota         *railQuota   `json:"quota"`
	LastSuccessAt *time.Time   `json:"last_success_at"`
	LastError     *railError   `json:"last_error"`
}

func (rl *rail) set(status, reason string) {
	rl.Status = status
	if reason != "" {
		rl.StatusReason = &reason
	}
}

// tierConfigured reports whether an LLM tier is on: the client wired into
// Extra (cmd/server/wire.go) when the key is present, else the env config.
func (s *Server) tierConfigured(key string, envOK bool) bool {
	if v, ok := s.Extra[key]; ok {
		c, isC := v.(llm.JSONCompleter)
		return isC && c != nil
	}
	return envOK
}

func (s *Server) ollamaConfigured() bool {
	return s.tierConfigured(jobs.ExtraOllama,
		strings.TrimSpace(s.Cfg.Env.OllamaURL) != "" && strings.TrimSpace(s.Cfg.Env.OllamaModel) != "")
}

func (s *Server) claudeConfigured() bool {
	return s.tierConfigured(jobs.ExtraClaude,
		strings.TrimSpace(s.Cfg.Env.AnthropicAPIKey) != "" && strings.TrimSpace(s.Cfg.LLM.ClaudeModel) != "")
}

func toRailError(e *db.RailEvent) *railError {
	if e == nil {
		return nil
	}
	return &railError{At: e.At.UTC(), Message: e.Message}
}

func errorNewerThanSuccess(a db.RailActivity) bool {
	return a.LastError != nil && (a.LastSuccess == nil || a.LastError.At.After(*a.LastSuccess))
}

func pct(used, limit float64) int { return int(math.Floor(used / limit * 100)) }

func fmtTime(t *time.Time) string {
	if t == nil {
		return "n/a"
	}
	return t.UTC().Format(time.RFC3339)
}

// platformRail builds a YouTube / Instagram / Arctic Shift rail.
func platformRail(id, name string, p model.Platform, configured bool, notConfigured string, b ratelimit.BreakerStatus,
	q railQuota, extraQuota *railQuota, act db.RailActivity) rail {
	ps := string(p)
	rl := rail{ID: id, Name: name, Platform: &ps, Configured: configured, Quota: &q,
		Breaker: &railBreaker{State: b.EffectiveState, ConsecutiveFailures: b.ConsecutiveFailures,
			PausedUntil: utcPtr(b.PausedUntil), BlockedUntil: utcPtr(b.BlockedUntil)},
		LastSuccessAt: act.LastSuccess}
	// The breaker's last_error is the newest request failure while the
	// failure streak is non-zero (it is kept, stale, after a success).
	if b.ConsecutiveFailures > 0 && b.LastError != "" {
		at, msg := b.UpdatedAt, b.LastError
		if act.LastError == nil || at.After(act.LastError.At) {
			act.LastError = &db.RailEvent{At: at, Message: msg}
		}
	}
	rl.LastError = toRailError(act.LastError)
	switch {
	case !configured:
		rl.set(RailOff, notConfigured)
	case (b.EffectiveState == db.BreakerOpen || b.EffectiveState == db.BreakerStopped) && b.Blocked:
		rl.set(RailPaused, fmt.Sprintf("breaker %s until %s", b.EffectiveState, fmtTime(b.BlockedUntil)))
	case b.EffectiveState == db.BreakerHalfOpen:
		rl.set(RailDegraded, "breaker half-open: the next request is a trial")
	case b.Blocked:
		rl.set(RailDegraded, "requests held until "+fmtTime(b.BlockedUntil))
	case q.Limit > 0 && q.Used >= 0.9*q.Limit:
		rl.set(RailDegraded, fmt.Sprintf("quota at %d%% of %s %s per %s", pct(q.Used, q.Limit), trimFloat(q.Limit), q.Unit, q.Window))
	case extraQuota != nil && extraQuota.Limit > 0 && extraQuota.Used >= 0.9*extraQuota.Limit:
		rl.set(RailDegraded, fmt.Sprintf("quota at %d%% of %s %s per %s", pct(extraQuota.Used, extraQuota.Limit),
			trimFloat(extraQuota.Limit), extraQuota.Unit, extraQuota.Window))
	case b.ConsecutiveFailures > 0:
		rl.set(RailDegraded, fmt.Sprintf("most recent request failed (%d in a row)", b.ConsecutiveFailures))
	case errorNewerThanSuccess(act):
		rl.set(RailDegraded, "last error is newer than the last success")
	default:
		rl.set(RailOK, "")
	}
	return rl
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func trimFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// GET /api/health/rails
func (s *Server) handleRails(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	st, err := ratelimit.Status(ctx, s.Pool, s.Cfg, now)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	acts, err := db.PlatformActivity(ctx, s.Pool)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	ollamaAct, err := db.OllamaActivity(ctx, s.Pool)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	claudeAct, err := db.ClaudeActivity(ctx, s.Pool)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	budget, err := db.BudgetDays(ctx, s.Pool, s.Cfg.Day(now), 1, s.Cfg.Env.LLMDailyCapUSD)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	breaker := func(p model.Platform) ratelimit.BreakerStatus {
		for _, b := range st.Breakers {
			if b.Platform == string(p) {
				return b
			}
		}
		return ratelimit.BreakerStatus{Breaker: db.NewBreaker(string(p)), EffectiveState: db.BreakerClosed}
	}

	rails := make([]rail, 0, 5)
	rails = append(rails, platformRail("youtube", "YouTube API", model.YouTube, st.Configured[string(model.YouTube)],
		"YOUTUBE_API_KEY is not set", breaker(model.YouTube),
		railQuota{Used: float64(st.YouTube.UnitsUsed), Limit: float64(st.YouTube.UnitsCap), Unit: "units", Window: "day"},
		&railQuota{Used: float64(st.YouTube.SearchCallsUsed), Limit: float64(st.YouTube.SearchCallsCap), Unit: "search calls", Window: "day"},
		acts[string(model.YouTube)]))
	rails = append(rails, platformRail("instagram", "Instagram Graph API", model.Instagram, st.Configured[string(model.Instagram)],
		"META_ACCESS_TOKEN and IG_BUSINESS_ACCOUNT_ID are required", breaker(model.Instagram),
		railQuota{Used: float64(st.Instagram.CallsThisHour), Limit: float64(st.Instagram.CallsPerHour), Unit: "calls", Window: "hour"},
		nil, acts[string(model.Instagram)]))
	rails = append(rails, platformRail("arctic_shift", "Arctic Shift", model.Reddit, st.Configured[string(model.Reddit)],
		"not configured", breaker(model.Reddit),
		railQuota{Used: float64(st.ArcticShift.RequestsToday), Limit: float64(st.ArcticShift.DailyCap), Unit: "requests", Window: "day"},
		nil, acts[string(model.Reddit)]))

	ollama := rail{ID: "ollama", Name: "Ollama", Configured: s.ollamaConfigured(),
		LastSuccessAt: ollamaAct.LastSuccess, LastError: toRailError(ollamaAct.LastError)}
	switch {
	case !ollama.Configured:
		ollama.set(RailOff, "OLLAMA_URL and OLLAMA_MODEL are required")
	case errorNewerThanSuccess(ollamaAct):
		ollama.set(RailDegraded, "last error is newer than the last success")
	default:
		ollama.set(RailOK, "")
	}
	rails = append(rails, ollama)

	today := budget[len(budget)-1]
	claude := rail{ID: "claude", Name: "Claude", Configured: s.claudeConfigured(),
		Quota:         &railQuota{Used: round6(today.SpentUSD), Limit: round6(today.CapUSD), Unit: "usd", Window: "day"},
		LastSuccessAt: claudeAct.LastSuccess, LastError: toRailError(claudeAct.LastError)}
	switch {
	case !claude.Configured:
		claude.set(RailOff, "ANTHROPIC_API_KEY and llm.claude_model are required")
	case today.CapUSD <= 0:
		claude.set(RailDegraded, "daily LLM cap is 0: no Claude call can be reserved")
	case today.SpentUSD >= 0.9*today.CapUSD:
		claude.set(RailDegraded, fmt.Sprintf("LLM spend at %d%% of the %s USD daily cap", pct(today.SpentUSD, today.CapUSD), trimFloat(today.CapUSD)))
	case errorNewerThanSuccess(claudeAct):
		claude.set(RailDegraded, "last error is newer than the last success")
	default:
		claude.set(RailOK, "")
	}
	rails = append(rails, claude)

	for i := range rails {
		if rails[i].LastSuccessAt != nil {
			t := rails[i].LastSuccessAt.UTC()
			rails[i].LastSuccessAt = &t
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"checked_at": now.UTC(), "rails": rails})
}

// ---------------------------------------------------------------- GET /api/exceptions

func encodeExceptionCursor(c *db.ExceptionCursor) *string {
	if c == nil {
		return nil
	}
	b, _ := json.Marshal(c)
	s := base64.RawURLEncoding.EncodeToString(b)
	return &s
}

func decodeExceptionCursor(s string) (*db.ExceptionCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	var c db.ExceptionCursor
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if c.ID == "" || c.At.IsZero() {
		return nil, fmt.Errorf("incomplete cursor")
	}
	return &c, nil
}

func timeParam(v, field string) (*time.Time, *FieldError) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return nil, &FieldError{field, "must be an RFC 3339 timestamp"}
	}
	return &t, nil
}

// GET /api/exceptions?type=&platform=&since=&until=&limit=&cursor=
func (s *Server) handleExceptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var errs []FieldError
	f := db.ExceptionFilter{ApproveAt: s.Cfg.Confidence.ApproveAt}
	if v := q.Get("type"); v != "" {
		for _, t := range strings.Split(v, ",") {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			if !slices.Contains(db.ExceptionTypes, t) {
				errs = append(errs, FieldError{"type", "unknown type " + strconv.Quote(t) + "; one of " + strings.Join(db.ExceptionTypes, ", ")})
				continue
			}
			if !slices.Contains(f.Types, t) {
				f.Types = append(f.Types, t)
			}
		}
	}
	if len(f.Types) == 0 {
		f.Types = slices.Clone(db.ExceptionTypes)
	}
	if p := q.Get("platform"); p != "" {
		switch model.Platform(p) {
		case model.YouTube, model.Instagram, model.Reddit:
			f.Platform = p
		default:
			errs = append(errs, FieldError{"platform", "must be youtube, instagram or reddit"})
		}
	}
	since, fe := timeParam(q.Get("since"), "since")
	if fe != nil {
		errs = append(errs, *fe)
	}
	until, fe := timeParam(q.Get("until"), "until")
	if fe != nil {
		errs = append(errs, *fe)
	}
	limit, err := intParam(q.Get("limit"), 50, 1, 200)
	if err != nil {
		errs = append(errs, FieldError{"limit", err.Error()})
	}
	f.Limit = limit
	if c := q.Get("cursor"); c != "" {
		if f.After, err = decodeExceptionCursor(c); err != nil {
			errs = append(errs, FieldError{"cursor", "invalid cursor"})
		}
	}
	f.Until = s.now()
	if until != nil {
		f.Until = *until
	}
	f.Since = f.Until.Add(-7 * 24 * time.Hour)
	if since != nil {
		f.Since = *since
	}
	if f.Since.After(f.Until) {
		errs = append(errs, FieldError{"since", "must not be after until"})
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	rows, next, err := db.ListExceptions(r.Context(), s.Pool, f)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	for i := range rows {
		rows[i].At = rows[i].At.UTC()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"exceptions":  rows,
		"next_cursor": encodeExceptionCursor(next),
		"types":       f.Types,
		"since":       f.Since.UTC(),
		"until":       f.Until.UTC(),
	})
}

// ---------------------------------------------------------------- GET /api/policy

type durJSON struct {
	Duration string  `json:"duration"` // Go duration string, e.g. "20m0s"
	Seconds  float64 `json:"seconds"`
}

func dur(d time.Duration) durJSON { return durJSON{Duration: d.String(), Seconds: d.Seconds()} }

type backoffJSON struct {
	Kind string `json:"kind"` // steps | exponential
	// steps
	Steps []durJSON `json:"steps"`
	// exponential
	Initial    *durJSON `json:"initial"`
	Multiplier *float64 `json:"multiplier"`
	Max        *durJSON `json:"max"`
	// both: +/- fraction applied to each wait
	Jitter float64 `json:"jitter"`
}

func describeBackoff(g ratelimit.GateConfig) backoffJSON {
	if g.NewBackOff == nil {
		return backoffJSON{Kind: "none", Steps: []durJSON{}}
	}
	switch b := g.NewBackOff().(type) {
	case *ratelimit.StepBackOff:
		out := backoffJSON{Kind: "steps", Steps: []durJSON{}, Jitter: b.Jitter}
		for _, d := range b.Steps {
			out.Steps = append(out.Steps, dur(d))
		}
		return out
	case *backoff.ExponentialBackOff:
		ini, mx, mult := dur(b.InitialInterval), dur(b.MaxInterval), b.Multiplier
		return backoffJSON{Kind: "exponential", Steps: []durJSON{}, Initial: &ini, Multiplier: &mult, Max: &mx,
			Jitter: b.RandomizationFactor}
	}
	return backoffJSON{Kind: "unknown", Steps: []durJSON{}}
}

type breakerPolicy struct {
	Platform               string      `json:"platform"`
	FailuresBeforePause    int         `json:"failures_before_pause"`
	PauseFor               durJSON     `json:"pause_for"`
	PausesBeforeStop       int         `json:"pauses_before_stop"`
	RateLimitPenaltyFactor float64     `json:"rate_limit_penalty_factor"`
	RateLimitPenaltyFor    durJSON     `json:"rate_limit_penalty_for"`
	Backoff                backoffJSON `json:"backoff"`
}

func breakerPolicyOf(g ratelimit.GateConfig) breakerPolicy {
	return breakerPolicy{Platform: g.Platform, FailuresBeforePause: g.FailuresBeforePause, PauseFor: dur(g.PauseFor),
		PausesBeforeStop: g.PausesBeforeStop, RateLimitPenaltyFactor: g.PenaltyFactor,
		RateLimitPenaltyFor: dur(g.PenaltyFor), Backoff: describeBackoff(g)}
}

// redditPerTargetWindow: fetch_target jobs are unique per target per clock
// hour (FetchArgs.InsertOpts, UniqueOpts.ByPeriod = time.Hour).
const redditPerTargetWindow = time.Hour

// GET /api/policy
func (s *Server) handlePolicy(w http.ResponseWriter, r *http.Request) {
	c := s.Cfg
	now := s.now()
	sch := c.Schedule
	days := []string{}
	for _, d := range sch.Days {
		d = strings.ToLower(strings.TrimSpace(d))
		if len(d) > 3 {
			d = d[:3]
		}
		days = append(days, d)
	}
	var next *time.Time
	if sch.Enabled {
		if spec, err := jobs.ParseSlotSpec(sch); err == nil {
			t := spec.Next(now).UTC()
			next = &t
		}
	}
	regions, noRegion, levels, err := db.RegionFocus(r.Context(), s.Pool)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	as, yt, ig := ratelimit.ArcticShiftConfig(c), ratelimit.YouTubeConfig(c), ratelimit.InstagramConfig(c)
	priors := map[string]float64{}
	for k, v := range c.Confidence.Priors {
		priors[k] = v
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"schedule": map[string]any{
			"enabled":           sch.Enabled,
			"days":              days,
			"time":              sch.At,
			"timezone":          c.Location().String(),
			"next_run_at":       next,
			"catch_up_on_start": sch.CatchUpOnStart,
		},
		"reddit_polling": map[string]any{
			"enabled":             sch.Enabled && sch.RedditPollEvery.Duration > 0,
			"interval":            dur(sch.RedditPollEvery.Duration),
			"per_target_window":   dur(redditPerTargetWindow),
			"final_refetch_after": dur(c.ArcticShift.RefetchAfter.Duration),
		},
		"limits": map[string]any{
			"arctic_shift": map[string]any{
				"daily_requests":        c.ArcticShift.DailyCap,
				"per_minute":            as.PerMinute,
				"min_interval":          dur(as.MinInterval),
				"max_jitter":            dur(as.MaxJitter),
				"page_limit":            c.ArcticShift.PageLimit,
				"comment_trees_per_day": c.ArcticShift.CommentTreesPerDay,
				"request_timeout":       dur(c.ArcticShift.RequestTimeout.Duration),
			},
			"youtube": map[string]any{
				"daily_units":             c.YouTube.DailyUnits,
				"search_calls_per_day":    c.YouTube.SearchCallsPerDay,
				"requests_per_second":     yt.PerSecond,
				"comment_pages_per_video": c.YouTube.CommentPagesPerVideo,
				"refresh_after":           dur(c.YouTube.RefreshAfter.Duration),
				"max_data_age":            dur(c.YouTube.MaxDataAge.Duration),
			},
			"instagram": map[string]any{
				"calls_per_hour":   ig.PerHour,
				"hashtags_enabled": c.Instagram.HashtagsEnabled,
				"media_limit":      c.Instagram.MediaLimit,
			},
			"per_target": map[string]any{
				"max_pages_per_target": c.Planner.MaxPagesPerTarget,
				"max_items_per_target": c.Planner.MaxItemsPerTarget,
				"max_lookback":         dur(c.Planner.MaxLookback.Duration),
			},
		},
		"cooldown": map[string]any{
			"breakers": []breakerPolicy{breakerPolicyOf(yt), breakerPolicyOf(ig), breakerPolicyOf(as)},
			"incremental": map[string]any{
				"overlap":              dur(c.Incremental.Overlap.Duration),
				"initial_lookback":     dur(c.Incremental.InitialLookback.Duration),
				"search_min_new_ratio": c.Incremental.SearchMinNewRatio,
				"search_low_pages":     c.Incremental.SearchLowPages,
			},
		},
		"llm": map[string]any{
			"daily_cap_usd":      c.Env.LLMDailyCapUSD,
			"run_cap_usd":        c.Planner.RunCapUSD,
			"claude_model":       c.LLM.ClaudeModel,
			"extract_max_tokens": c.LLM.ExtractMaxTokens,
			"tiers": map[string]bool{
				"ollama": s.ollamaConfigured(),
				"claude": s.claudeConfigured(),
			},
			"calibration_sample_rate":             c.LLM.CalibrationSampleRate,
			"low_confidence_escalation_threshold": c.LLM.OllamaLowConfidence,
			"high_value_min_score":                c.LLM.HighValueMinScore,
			"batch_min_items":                     c.LLM.BatchMinItems,
			"batch_poll_every":                    dur(c.LLM.BatchPollEvery.Duration),
		},
		"confidence": map[string]any{
			"approve_at":             c.Confidence.ApproveAt,
			"review_at":              c.Confidence.ReviewAt,
			"min_trigram_similarity": c.Confidence.MinTrigramSimilarity,
			"priors":                 priors,
		},
		"region_focus": map[string]any{
			"regions":                regions,
			"targets_without_region": noRegion,
			"levels":                 levels,
		},
	})
}
