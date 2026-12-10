package ratelimit

import (
	"time"

	"github.com/cenkalti/backoff/v5"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/model"
)

// Defaults shared by the platform configs below.
const (
	DefaultMaxInlineWait = 2 * time.Minute
	resetExtraMin        = 10 * time.Second // "sleep until X-RateLimit-Reset plus 10-30s"
	resetExtraMax        = 30 * time.Second
	defaultReset         = time.Minute
)

func durations(ds []config.Duration) []time.Duration {
	out := make([]time.Duration, len(ds))
	for i, d := range ds {
		out[i] = d.Duration
	}
	return out
}

// ArcticShiftConfig: one request every 3s plus 0-2s jitter, at most 15 per
// minute, backoff 30s/2m/8m on 403/5xx, breaker 3 failures -> 30m pause,
// 3 pauses -> stopped until the next IST day, 429 -> hold until reset +
// 10-30s then half rate for 1h.
func ArcticShiftConfig(cfg config.Config) GateConfig {
	a := cfg.ArcticShift
	steps := durations(a.Backoff)
	return GateConfig{
		Platform:            string(model.Reddit),
		Location:            cfg.Location(),
		MinInterval:         a.MinInterval.Duration,
		MaxJitter:           a.MaxJitter.Duration,
		PerMinute:           a.PerMinute,
		FailuresBeforePause: a.FailuresBeforePause,
		PauseFor:            a.PauseFor.Duration,
		PausesBeforeStop:    a.PausesBeforeStop,
		NewBackOff:          func() backoff.BackOff { return &StepBackOff{Steps: steps, Jitter: 0.2} },
		PenaltyFactor:       0.5,
		PenaltyFor:          a.RateLimitPenalty.Duration,
		ResetExtraMin:       resetExtraMin,
		ResetExtraMax:       resetExtraMax,
		DefaultReset:        defaultReset,
		MaxInlineWait:       DefaultMaxInlineWait,
	}
}

// YouTubeConfig: quota is the real limit (units, search calls); the bucket
// only keeps bursts polite (5 requests/s). The breaker policy mirrors Arctic
// Shift's counts with exponential backoff.
func YouTubeConfig(cfg config.Config) GateConfig {
	a := cfg.ArcticShift
	return GateConfig{
		Platform:            string(model.YouTube),
		Location:            cfg.Location(),
		PerSecond:           5,
		BurstSec:            5,
		FailuresBeforePause: a.FailuresBeforePause,
		PauseFor:            a.PauseFor.Duration,
		PausesBeforeStop:    a.PausesBeforeStop,
		NewBackOff:          NewExponential,
		PenaltyFactor:       0.5,
		PenaltyFor:          time.Hour,
		ResetExtraMin:       resetExtraMin,
		ResetExtraMax:       resetExtraMax,
		DefaultReset:        defaultReset,
		MaxInlineWait:       DefaultMaxInlineWait,
	}
}

// InstagramConfig: about 200 Graph calls per hour (Business Discovery falls
// under the Platform Rate Limit of 200 calls per user per rolling hour),
// enforced by an hourly token bucket with burst 1 plus the hourly quota.
func InstagramConfig(cfg config.Config) GateConfig {
	a := cfg.ArcticShift
	return GateConfig{
		Platform:            string(model.Instagram),
		Location:            cfg.Location(),
		PerHour:             cfg.Instagram.CallsPerHour,
		FailuresBeforePause: a.FailuresBeforePause,
		PauseFor:            a.PauseFor.Duration,
		PausesBeforeStop:    a.PausesBeforeStop,
		NewBackOff:          NewExponential,
		PenaltyFactor:       0.5,
		PenaltyFor:          time.Hour,
		ResetExtraMin:       resetExtraMin,
		ResetExtraMax:       resetExtraMax,
		DefaultReset:        defaultReset,
		MaxInlineWait:       DefaultMaxInlineWait,
	}
}

// Gates holds the one process-wide gate per platform.
type Gates map[model.Platform]*Gate

// NewGates builds the three platform gates sharing o's stores and clock.
func NewGates(cfg config.Config, o GateOptions) Gates {
	return Gates{
		model.Reddit:    NewGate(ArcticShiftConfig(cfg), o),
		model.YouTube:   NewGate(YouTubeConfig(cfg), o),
		model.Instagram: NewGate(InstagramConfig(cfg), o),
	}
}
