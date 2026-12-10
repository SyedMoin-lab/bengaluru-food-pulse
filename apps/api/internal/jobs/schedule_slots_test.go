package jobs

import (
	"testing"
	"time"

	"food-pulse/api/internal/config"
)

func istSpec(t *testing.T) (SlotSpec, *time.Location) {
	t.Helper()
	spec, err := ParseSlotSpec(config.Default().Schedule)
	if err != nil {
		t.Fatal(err)
	}
	return spec, spec.Loc
}

func TestSlotPreviousAndNext(t *testing.T) {
	spec, ist := istSpec(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, ist) }
	utc := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	// December 2026: Mon 7, Wed 9, Fri 11, Sun 13, Mon 14.
	cases := []struct {
		name       string
		now        time.Time
		prev, next time.Time
	}{
		{"wed one minute before slot", at(2026, 12, 9, 5, 59), at(2026, 12, 7, 6, 0), at(2026, 12, 9, 6, 0)},
		{"wed exactly at slot", at(2026, 12, 9, 6, 0), at(2026, 12, 9, 6, 0), at(2026, 12, 11, 6, 0)},
		{"wed one minute after slot", at(2026, 12, 9, 6, 1), at(2026, 12, 9, 6, 0), at(2026, 12, 11, 6, 0)},
		{"thursday noon", at(2026, 12, 10, 12, 0), at(2026, 12, 9, 6, 0), at(2026, 12, 11, 6, 0)},
		{"friday exactly at slot", at(2026, 12, 11, 6, 0), at(2026, 12, 11, 6, 0), at(2026, 12, 14, 6, 0)},
		{"saturday", at(2026, 12, 12, 9, 0), at(2026, 12, 11, 6, 0), at(2026, 12, 14, 6, 0)},
		{"sunday late night", at(2026, 12, 13, 23, 59), at(2026, 12, 11, 6, 0), at(2026, 12, 14, 6, 0)},
		{"monday before slot", at(2026, 12, 14, 5, 0), at(2026, 12, 11, 6, 0), at(2026, 12, 14, 6, 0)},
		// Time zone: IST has no DST and is UTC+5:30.
		{"monday 06:00 IST given in UTC", utc(2026, 12, 14, 0, 30), at(2026, 12, 14, 6, 0), at(2026, 12, 16, 6, 0)},
		{"sunday in UTC is monday 04:30 in IST", utc(2026, 12, 13, 23, 0), at(2026, 12, 11, 6, 0), at(2026, 12, 14, 6, 0)},
		{"sunday 00:45 UTC = 06:15 IST sunday", utc(2026, 12, 13, 0, 45), at(2026, 12, 11, 6, 0), at(2026, 12, 14, 6, 0)},
		{"wed 00:29 UTC = 05:59 IST", utc(2026, 12, 9, 0, 29), at(2026, 12, 7, 6, 0), at(2026, 12, 9, 6, 0)},
		// Year boundary: Wed 30 Dec 2026, Fri 1 Jan 2027.
		{"new year's eve", at(2026, 12, 31, 20, 0), at(2026, 12, 30, 6, 0), at(2027, 1, 1, 6, 0)},
		{"new year's day before slot", at(2027, 1, 1, 5, 0), at(2026, 12, 30, 6, 0), at(2027, 1, 1, 6, 0)},
		// Mid-year, when Europe/US shift clocks: IST does not.
		{"july wednesday", at(2026, 7, 1, 6, 30), at(2026, 7, 1, 6, 0), at(2026, 7, 3, 6, 0)},
	}
	for _, c := range cases {
		if got := spec.Previous(c.now); !got.Equal(c.prev) {
			t.Errorf("%s: Previous(%v) = %v, want %v", c.name, c.now, got, c.prev)
		}
		if got := spec.Next(c.now); !got.Equal(c.next) {
			t.Errorf("%s: Next(%v) = %v, want %v", c.name, c.now, got, c.next)
		}
		if p, n := spec.Previous(c.now), spec.Next(c.now); !(p.Before(n) && !p.After(c.now) && n.After(c.now)) {
			t.Errorf("%s: prev %v / next %v do not bracket now", c.name, p, n)
		}
	}
}

func TestSlotSundaysAndSingleDay(t *testing.T) {
	ist, _ := time.LoadLocation("Asia/Kolkata")
	spec, err := ParseSlotSpec(config.Schedule{Timezone: "Asia/Kolkata", Days: []string{"Sunday"}, At: "23:30"})
	if err != nil {
		t.Fatal(err)
	}
	// Sun 13 Dec 2026 23:30 IST.
	if got := spec.Previous(time.Date(2026, 12, 13, 23, 29, 0, 0, ist)); !got.Equal(time.Date(2026, 12, 6, 23, 30, 0, 0, ist)) {
		t.Fatalf("previous %v", got)
	}
	if got := spec.Previous(time.Date(2026, 12, 13, 23, 30, 0, 0, ist)); !got.Equal(time.Date(2026, 12, 13, 23, 30, 0, 0, ist)) {
		t.Fatalf("previous at slot %v", got)
	}
	if got := spec.Next(time.Date(2026, 12, 13, 23, 30, 0, 0, ist)); !got.Equal(time.Date(2026, 12, 20, 23, 30, 0, 0, ist)) {
		t.Fatalf("next %v", got)
	}
}

func TestParseSlotSpec(t *testing.T) {
	spec, err := ParseSlotSpec(config.Schedule{Timezone: "Asia/Kolkata", Days: []string{"Monday", " WED ", "fri", "mon"}, At: "06:00"})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Days) != 3 || spec.Days[0] != time.Monday || spec.Days[1] != time.Wednesday || spec.Days[2] != time.Friday {
		t.Fatalf("days %v", spec.Days)
	}
	for _, bad := range []config.Schedule{
		{Timezone: "Asia/Kolkata", Days: []string{"funday"}, At: "06:00"},
		{Timezone: "Asia/Kolkata", Days: nil, At: "06:00"},
		{Timezone: "Asia/Kolkata", Days: []string{"mon"}, At: "6am"},
		{Timezone: "Mars/Olympus", Days: []string{"mon"}, At: "06:00"},
	} {
		if _, err := ParseSlotSpec(bad); err == nil {
			t.Errorf("ParseSlotSpec(%+v) accepted", bad)
		}
	}
}

func TestNeedsCatchUp(t *testing.T) {
	prev := time.Date(2026, 12, 9, 0, 30, 0, 0, time.UTC)
	before, after := prev.Add(-time.Minute), prev.Add(time.Minute)
	cases := []struct {
		last *time.Time
		prev time.Time
		want bool
	}{
		{nil, prev, true},
		{&before, prev, true},
		{&prev, prev, false},
		{&after, prev, false},
		{nil, time.Time{}, false},
	}
	for i, c := range cases {
		if got := NeedsCatchUp(c.last, c.prev); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}

func TestPeriodicJobs(t *testing.T) {
	cfg := config.Default()
	d := &Deps{Cfg: cfg}
	jobs, err := periodicJobs(d)
	if err != nil || len(jobs) != 3 {
		t.Fatalf("enabled: %d jobs, err %v", len(jobs), err)
	}
	d.Cfg.Schedule.Enabled = false
	if jobs, err := periodicJobs(d); err != nil || len(jobs) != 1 {
		t.Fatalf("disabled: %d jobs (want only youtube_refresh), err %v", len(jobs), err)
	}
	d.Cfg.Schedule.Enabled = true
	d.Cfg.Schedule.RedditPollEvery = config.D(0)
	if jobs, err := periodicJobs(d); err != nil || len(jobs) != 2 {
		t.Fatalf("no poll: %d jobs, err %v", len(jobs), err)
	}
	d.Cfg.Schedule.RedditPollEvery = config.D(30 * time.Second)
	if _, err := periodicJobs(d); err == nil {
		t.Fatal("sub-minute poll interval accepted")
	}
}
