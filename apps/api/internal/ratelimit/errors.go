package ratelimit

import (
	"errors"
	"fmt"
	"time"
)

// ErrBlocked matches every *BlockedError with errors.Is.
var ErrBlocked = errors.New("platform blocked")

// Block kinds.
const (
	KindQuota   = "quota"   // a daily or hourly cap was reached
	KindBreaker = "breaker" // breaker open or platform stopped for the day
	KindRate    = "rate"    // a 429/backoff hold or limiter wait too long to sleep inline
)

// BlockedError means a request may not be sent before Until. Fetch workers
// turn it into river.JobSnooze instead of failing the job.
type BlockedError struct {
	Platform string
	Kind     string
	Until    time.Time
	Reason   string
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("%s blocked until %s (%s): %s", e.Platform, e.Until.UTC().Format(time.RFC3339), e.Kind, e.Reason)
}

func (e *BlockedError) Is(target error) bool { return target == ErrBlocked }

// Wait returns how long to snooze from now (at least one second).
func (e *BlockedError) Wait(now time.Time) time.Duration {
	d := e.Until.Sub(now)
	if d < time.Second {
		d = time.Second
	}
	return d
}

// AsBlocked unwraps a *BlockedError.
func AsBlocked(err error) (*BlockedError, bool) {
	var b *BlockedError
	if errors.As(err, &b) {
		return b, true
	}
	return nil, false
}

// DayOf returns t's calendar day in loc as midnight UTC (the same convention
// as config.Config.Day, which is how pgx sends a date).
func DayOf(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// NextMidnight returns the start of the next calendar day in loc.
func NextMidnight(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, loc)
}

// NextHour returns the start of the next clock hour in loc.
func NextHour(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	y, m, d := lt.Date()
	return time.Date(y, m, d, lt.Hour()+1, 0, 0, 0, loc)
}
