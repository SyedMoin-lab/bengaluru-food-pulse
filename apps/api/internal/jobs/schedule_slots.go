package jobs

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"food-pulse/api/internal/config"
)

// SlotSpec is the full-run schedule: weekdays at HH:MM in a time zone
// (Mon/Wed/Fri 06:00 Asia/Kolkata by default). It implements
// river.PeriodicSchedule.
type SlotSpec struct {
	Days   []time.Weekday
	Hour   int
	Minute int
	Loc    *time.Location
}

var weekdayNames = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// ParseSlotSpec reads schedule.days, schedule.at and schedule.timezone.
func ParseSlotSpec(s config.Schedule) (SlotSpec, error) {
	var spec SlotSpec
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return spec, fmt.Errorf("schedule.timezone: %w", err)
	}
	at, err := time.Parse("15:04", s.At)
	if err != nil {
		return spec, fmt.Errorf("schedule.at: %w", err)
	}
	for _, d := range s.Days {
		name := strings.ToLower(strings.TrimSpace(d))
		if len(name) > 3 {
			name = name[:3] // "monday" -> "mon"
		}
		wd, ok := weekdayNames[name]
		if !ok {
			return spec, fmt.Errorf("schedule.days: unknown day %q", d)
		}
		if !slices.Contains(spec.Days, wd) {
			spec.Days = append(spec.Days, wd)
		}
	}
	if len(spec.Days) == 0 {
		return spec, errors.New("schedule.days is empty")
	}
	spec.Hour, spec.Minute, spec.Loc = at.Hour(), at.Minute(), loc
	return spec, nil
}

func (s SlotSpec) slotOn(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, s.Hour, s.Minute, 0, 0, s.Loc)
}

// Previous returns the latest slot at or before now (a slot exactly at now
// counts as passed).
func (s SlotSpec) Previous(now time.Time) time.Time {
	y, m, d := now.In(s.Loc).Date()
	for i := 0; i <= 7; i++ {
		c := s.slotOn(y, m, d-i)
		if slices.Contains(s.Days, c.Weekday()) && !c.After(now) {
			return c
		}
	}
	return time.Time{}
}

// Next returns the earliest slot strictly after now.
func (s SlotSpec) Next(now time.Time) time.Time {
	y, m, d := now.In(s.Loc).Date()
	for i := 0; i <= 7; i++ {
		c := s.slotOn(y, m, d+i)
		if slices.Contains(s.Days, c.Weekday()) && c.After(now) {
			return c
		}
	}
	return now.Add(24 * time.Hour)
}

// NeedsCatchUp reports whether the last full scheduled (or catch-up) run is
// older than the previous slot, i.e. a slot was missed while the server was
// down. With no run at all it is true.
func NeedsCatchUp(lastRun *time.Time, previousSlot time.Time) bool {
	if previousSlot.IsZero() {
		return false
	}
	return lastRun == nil || lastRun.Before(previousSlot)
}
