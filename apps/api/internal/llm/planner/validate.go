package planner

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/model"
)

var (
	channelIDRe  = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
	igUserRe     = regexp.MustCompile(`^[A-Za-z0-9._]{1,30}$`)
	hashtagRe    = regexp.MustCompile(`^[\p{L}\p{N}_]{1,100}$`)
	subredditRe  = regexp.MustCompile(`^[a-z0-9_]{2,21}$`)
	maxQueryLen  = 120
	regionLevels = []string{"country", "state", "district", "city", "locality"}
)

// Change is one value the server dropped, clamped or corrected.
type Change struct {
	Field  string `json:"field"`
	Value  any    `json:"value,omitempty"`
	To     any    `json:"to,omitempty"`
	Reason string `json:"reason"`
}

// Validation lists every change the server made to the model's plan.
type Validation struct {
	Dropped   []Change `json:"dropped"`
	Clamped   []Change `json:"clamped"`
	Corrected []Change `json:"corrected"`
}

func (v *Validation) drop(field string, value any, reason string) {
	v.Dropped = append(v.Dropped, Change{Field: field, Value: value, Reason: reason})
}

func (v *Validation) clamp(field string, from, to any, reason string) {
	v.Clamped = append(v.Clamped, Change{Field: field, Value: from, To: to, Reason: reason})
}

// Problem is a reason the plan cannot be used at all.
type Problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// InvalidPlanError: the plan failed validation (422).
type InvalidPlanError struct {
	Problems   []Problem
	Validation Validation
}

func (e *InvalidPlanError) Error() string {
	var parts []string
	for _, p := range e.Problems {
		parts = append(parts, p.Field+": "+p.Message)
	}
	return "invalid plan: " + strings.Join(parts, "; ")
}

// Validate checks raw model output against the schema and the server's rules
// and returns the plan to store. regions is the flat region list (with
// aliases); now decides "today" and the lookback bound in cfg's zone.
func Validate(cfg config.Config, regions []*model.Region, raw []byte, now time.Time) (Plan, Validation, error) {
	v := Validation{Dropped: []Change{}, Clamped: []Change{}, Corrected: []Change{}}
	if err := CheckSchema(raw); err != nil {
		return Plan{}, v, &InvalidPlanError{Problems: []Problem{{Field: "plan", Message: err.Error()}}, Validation: v}
	}
	var rp RawPlan
	if err := json.Unmarshal(raw, &rp); err != nil {
		return Plan{}, v, &InvalidPlanError{Problems: []Problem{{Field: "plan", Message: err.Error()}}, Validation: v}
	}
	var problems []Problem
	pc := cfg.Planner
	p := Plan{Queries: []string{}, Subreddits: []string{}, YouTubeChannels: []string{}, IGAccounts: []string{}, Hashtags: []string{}}

	// Platforms: allowlist, de-duplicated, canonical order.
	for _, pl := range rp.Platforms {
		switch {
		case !slices.Contains(pc.PlatformAllowlist, pl):
			v.drop("platforms", pl, "not in the platform allowlist")
		case slices.Contains(p.Platforms, pl):
		default:
			p.Platforms = append(p.Platforms, pl)
		}
	}
	sort.Strings(p.Platforms)
	if len(p.Platforms) == 0 {
		problems = append(problems, Problem{"platforms", "no allowed platform left; allowed: " + strings.Join(pc.PlatformAllowlist, ", ")})
	}
	has := func(pl model.Platform) bool { return slices.Contains(p.Platforms, string(pl)) }

	// Region.
	if r, corrected, err := resolveRegion(regions, rp.Region); err != nil {
		problems = append(problems, Problem{"region", err.Error()})
	} else {
		p.Region = r
		if corrected != "" {
			v.Corrected = append(v.Corrected, Change{Field: "region", Value: rp.Region, To: r, Reason: corrected})
		}
	}

	maxKind := pc.MaxTargetsPerKind
	capList := func(field string, list []string, limit int) []string {
		if limit > 0 && len(list) > limit {
			for _, x := range list[limit:] {
				v.drop(field, x, fmt.Sprintf("over the limit of %d", limit))
			}
			return list[:limit]
		}
		return list
	}
	platformGate := func(field string, list []string, pl model.Platform) []string {
		if len(list) > 0 && !has(pl) {
			for _, x := range list {
				v.drop(field, x, string(pl)+" is not a planned platform")
			}
			return nil
		}
		return list
	}

	// YouTube search queries.
	var qs []string
	for _, q := range rp.Queries {
		q = strings.Join(strings.Fields(q), " ")
		switch {
		case q == "":
			v.drop("queries", q, "empty")
		case len(q) > maxQueryLen:
			v.drop("queries", q, fmt.Sprintf("longer than %d characters", maxQueryLen))
		case containsFold(qs, q):
		default:
			qs = append(qs, q)
		}
	}
	qs = platformGate("queries", qs, model.YouTube)
	p.Queries = append(p.Queries, capList("queries", qs, pc.MaxQueries)...)

	// Subreddits: normalize, allowlist (case-insensitive).
	var subs []string
	for _, s := range rp.Subreddits {
		n := NormalizeSubreddit(s)
		switch {
		case !subredditRe.MatchString(n):
			v.drop("subreddits", s, "not a valid subreddit name")
		case !containsFold(pc.SubredditAllowlist, n):
			v.drop("subreddits", s, "not in the subreddit allowlist")
		case slices.Contains(subs, n):
		default:
			subs = append(subs, n)
		}
	}
	subs = platformGate("subreddits", subs, model.Reddit)
	p.Subreddits = append(p.Subreddits, capList("subreddits", subs, maxKind)...)

	// YouTube channel ids.
	var chans []string
	for _, c := range rp.YouTubeChannels {
		c = strings.TrimSpace(c)
		switch {
		case !channelIDRe.MatchString(c):
			v.drop("youtube_channels", c, "not a YouTube channel id (UC + 22 characters)")
		case slices.Contains(chans, c):
		default:
			chans = append(chans, c)
		}
	}
	chans = platformGate("youtube_channels", chans, model.YouTube)
	p.YouTubeChannels = append(p.YouTubeChannels, capList("youtube_channels", chans, maxKind)...)

	// Instagram usernames.
	var accts []string
	for _, a := range rp.IGAccounts {
		n := strings.TrimPrefix(strings.TrimSpace(a), "@")
		switch {
		case !igUserRe.MatchString(n):
			v.drop("ig_accounts", a, "not a valid Instagram username")
		case containsFold(accts, n):
		default:
			accts = append(accts, strings.ToLower(n))
		}
	}
	accts = platformGate("ig_accounts", accts, model.Instagram)
	p.IGAccounts = append(p.IGAccounts, capList("ig_accounts", accts, maxKind)...)

	// Hashtags: only when enabled.
	var tags []string
	for _, h := range rp.Hashtags {
		n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(h), "#"))
		switch {
		case !cfg.Instagram.HashtagsEnabled:
			v.drop("hashtags", h, "Instagram hashtag search is disabled")
		case !hashtagRe.MatchString(n):
			v.drop("hashtags", h, "not a valid hashtag")
		case slices.Contains(tags, n):
		default:
			tags = append(tags, n)
		}
	}
	tags = platformGate("hashtags", tags, model.Instagram)
	p.Hashtags = append(p.Hashtags, capList("hashtags", tags, maxKind)...)

	// Limits.
	p.Limits = rp.Limits
	clampInt := func(field string, val *int, limit int) {
		switch {
		case *val <= 0:
			v.clamp(field, *val, limit, "must be positive; using the server limit")
			*val = limit
		case limit > 0 && *val > limit:
			v.clamp(field, *val, limit, fmt.Sprintf("above the server limit of %d", limit))
			*val = limit
		}
	}
	clampInt("limits.max_pages", &p.Limits.MaxPages, pc.MaxPagesPerTarget)
	clampInt("limits.max_items", &p.Limits.MaxItems, pc.MaxItemsPerTarget)

	// date_from: a day in cfg's zone, not in the future, within MaxLookback.
	if rp.DateFrom != nil && strings.TrimSpace(*rp.DateFrom) != "" {
		loc := cfg.Location()
		raw := strings.TrimSpace(*rp.DateFrom)
		d, err := time.ParseInLocation("2006-01-02", raw, loc)
		if err != nil {
			if t, err2 := time.Parse(time.RFC3339, raw); err2 == nil {
				d, err = time.Date(t.In(loc).Year(), t.In(loc).Month(), t.In(loc).Day(), 0, 0, 0, 0, loc), nil
			}
		}
		today := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
		switch {
		case err != nil:
			problems = append(problems, Problem{"date_from", "must be a date as YYYY-MM-DD"})
		case d.After(today):
			problems = append(problems, Problem{"date_from", "must not be in the future (today is " + today.Format("2006-01-02") + ")"})
		default:
			if pc.MaxLookback.Duration > 0 {
				earliest := today.Add(-pc.MaxLookback.Duration)
				earliest = time.Date(earliest.Year(), earliest.Month(), earliest.Day(), 0, 0, 0, 0, loc)
				if d.Before(earliest) {
					v.clamp("date_from", raw, earliest.Format("2006-01-02"),
						fmt.Sprintf("older than the %d-day lookback", int(pc.MaxLookback.Hours()/24)))
					d = earliest
				}
			}
			s := d.Format("2006-01-02")
			p.DateFrom = &s
		}
	}

	if len(problems) == 0 && p.Targets() == 0 {
		problems = append(problems, Problem{"plan", "no crawlable targets left after validation"})
	}
	if len(problems) > 0 {
		return Plan{}, v, &InvalidPlanError{Problems: problems, Validation: v}
	}
	return p, v, nil
}

// NormalizeSubreddit strips r/ and /r/ and lowercases.
func NormalizeSubreddit(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "/")
	if len(s) >= 2 && strings.EqualFold(s[:2], "r/") {
		s = s[2:]
	}
	return strings.ToLower(strings.Trim(s, "/ "))
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// resolveRegion matches the model's region by name or alias (case
// insensitive), preferring the stated level. It returns a note when the
// level had to be corrected.
func resolveRegion(regions []*model.Region, rr RawRegion) (Region, string, error) {
	name := strings.TrimSpace(rr.Name)
	var matches []*model.Region
	for _, r := range regions {
		if strings.EqualFold(r.Name, name) || containsFold(r.Aliases, name) {
			matches = append(matches, r)
		}
	}
	if name == "" || len(matches) == 0 {
		var valid []string
		for _, r := range regions {
			valid = append(valid, r.Name+" ("+r.Level+")")
		}
		return Region{}, "", fmt.Errorf("unknown region %q; valid regions: %s", name, strings.Join(valid, ", "))
	}
	best := matches[0]
	for _, m := range matches {
		if m.Level == rr.Level {
			best = m
			break
		}
	}
	note := ""
	if best.Level != rr.Level {
		note = "region level corrected to the level in the regions table"
		if !slices.Contains(regionLevels, rr.Level) {
			note = "unknown level replaced"
		}
	}
	return Region{ID: best.ID, Name: best.Name, Level: best.Level}, note, nil
}
