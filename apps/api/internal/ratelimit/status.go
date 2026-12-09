package ratelimit

import (
	"context"
	"time"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
)

// QuotaStatus is what GET /api/quotas returns: today's usage against every
// cap (IST day) and each platform's breaker.
type QuotaStatus struct {
	Day         string           `json:"day"`  // IST date, YYYY-MM-DD
	Hour        int              `json:"hour"` // IST hour 0-23
	Instagram   InstagramQuota   `json:"instagram"`
	ArcticShift ArcticShiftQuota `json:"arctic_shift"`
	Breakers    []BreakerStatus  `json:"breakers"`
	Configured  map[string]bool  `json:"configured"` // credentials present
	Metrics     []db.QuotaRow    `json:"metrics"`    // raw quota_usage rows for today
}

type InstagramQuota struct {
	CallsThisHour     int64 `json:"calls_this_hour"`
	CallsPerHour      int64 `json:"calls_per_hour"`
	CallsLeftThisHour int64 `json:"calls_left_this_hour"`
	CallsToday        int64 `json:"calls_today"`
}

type ArcticShiftQuota struct {
	RequestsToday     int64 `json:"requests_today"`
	DailyCap          int64 `json:"daily_cap"`
	RequestsLeft      int64 `json:"requests_left"`
	CommentTreesToday int64 `json:"comment_trees_today"`
	CommentTreesCap   int64 `json:"comment_trees_cap"`
}

// BreakerStatus is a breaker row plus what it means right now.
type BreakerStatus struct {
	db.Breaker
	// EffectiveState: closed, open, half_open (pause over, next request is a
	// trial) or stopped.
	EffectiveState string `json:"effective_state"`
	// Blocked is true while requests are refused or held (pause, stop, 429
	// hold, backoff step).
	Blocked      bool       `json:"blocked"`
	BlockedUntil *time.Time `json:"blocked_until_effective,omitempty"`
}

func left(capacity, used int64) int64 { return max(0, capacity-used) }

// Status reads quota_usage and platform_breakers for the IST day of now.
// Signature for phase 3: ratelimit.Status(ctx, pool, cfg, time.Now()).
func Status(ctx context.Context, q db.DBTX, cfg config.Config, now time.Time) (QuotaStatus, error) {
	loc := cfg.Location()
	day := DayOf(now, loc)
	hour := now.In(loc).Hour()
	s := QuotaStatus{
		Day:  day.Format("2006-01-02"),
		Hour: hour,
		Configured: map[string]bool{
			string(model.Reddit):    true,
			string(model.Instagram): cfg.Env.MetaAccessToken != "" && cfg.Env.IGBusinessAccountID != "",
		},
	}
	rows, err := db.QuotaForDay(ctx, q, day)
	if err != nil {
		return s, err
	}
	s.Metrics = rows
	get := func(platform model.Platform, metric string) int64 {
		for _, r := range rows {
			if r.Platform == string(platform) && r.Metric == metric {
				return r.Used
			}
		}
		return 0
	}

	s.Instagram = InstagramQuota{
		CallsThisHour: get(model.Instagram, db.HourMetric(hour)),
		CallsPerHour:  int64(cfg.Instagram.CallsPerHour),
		CallsToday:    get(model.Instagram, db.MetricRequests),
	}
	s.Instagram.CallsLeftThisHour = left(s.Instagram.CallsPerHour, s.Instagram.CallsThisHour)

	a := cfg.ArcticShift
	s.ArcticShift = ArcticShiftQuota{
		RequestsToday:     get(model.Reddit, db.MetricRequests),
		DailyCap:          int64(a.DailyCap),
		CommentTreesToday: get(model.Reddit, db.MetricCommentTrees),
		CommentTreesCap:   int64(a.CommentTreesPerDay),
	}
	s.ArcticShift.RequestsLeft = left(s.ArcticShift.DailyCap, s.ArcticShift.RequestsToday)

	stored, err := db.ListBreakers(ctx, q)
	if err != nil {
		return s, err
	}
	byPlatform := map[string]db.Breaker{}
	for _, b := range stored {
		byPlatform[b.Platform] = b
	}
	for _, p := range []model.Platform{model.Reddit, model.Instagram} {
		b, ok := byPlatform[string(p)]
		if !ok {
			b = db.NewBreaker(string(p))
		}
		s.Breakers = append(s.Breakers, describeBreaker(b, now))
	}
	return s, nil
}

func describeBreaker(b db.Breaker, now time.Time) BreakerStatus {
	bs := BreakerStatus{Breaker: b, EffectiveState: b.State}
	switch b.State {
	case db.BreakerOpen, db.BreakerStopped:
		if b.PausedUntil != nil && now.Before(*b.PausedUntil) {
			bs.Blocked, bs.BlockedUntil = true, b.PausedUntil
		} else if b.State == db.BreakerOpen {
			bs.EffectiveState = db.BreakerHalfOpen
		} else {
			bs.EffectiveState = db.BreakerClosed
		}
	}
	if b.BlockedUntil != nil && now.Before(*b.BlockedUntil) {
		if !bs.Blocked || b.BlockedUntil.After(*bs.BlockedUntil) {
			bs.BlockedUntil = b.BlockedUntil
		}
		bs.Blocked = true
	}
	return bs
}
