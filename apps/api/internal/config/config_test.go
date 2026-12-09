package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaultValidates(t *testing.T) {
	c := Default()
	c.Env.LLMDailyCapUSD = 0.5
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadReadsYAMLDurationsAndEnv(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("timezone: Asia/Kolkata\narctic_shift:\n  min_interval: 4s\n  backoff: [10s, 1m]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "postgres://x@localhost/y")
	t.Setenv("LLM_DAILY_CAP_USD", "0.25")
	t.Setenv("TZ", "Asia/Kolkata")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.ArcticShift.MinInterval.Duration != 4*time.Second {
		t.Errorf("min_interval = %v", c.ArcticShift.MinInterval)
	}
	if len(c.ArcticShift.Backoff) != 2 || c.ArcticShift.Backoff[1].Duration != time.Minute {
		t.Errorf("backoff = %v", c.ArcticShift.Backoff)
	}
	if c.Timezone != "Asia/Kolkata" {
		t.Errorf("timezone = %q", c.Timezone)
	}
	if c.ArcticShift.DailyCap != 2000 {
		t.Errorf("unset key lost its default: daily_cap = %d", c.ArcticShift.DailyCap)
	}
	if c.Env.LLMDailyCapUSD != 0.25 {
		t.Errorf("cap = %v", c.Env.LLMDailyCapUSD)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("schedule:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "postgres://x@localhost/y")
	if _, err := Load(p); err == nil {
		t.Fatal("a removed setting (schedule) must be rejected, not ignored")
	}
}

// The shipped config.yaml must parse with the strict loader.
func TestShippedConfigLoads(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x@localhost/y")
	if _, err := Load(filepath.Join("..", "..", "config.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestDayUsesIST(t *testing.T) {
	c := Default()
	// 20:00 UTC on Dec 8 is 01:30 IST on Dec 9.
	got := c.Day(time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC))
	if want := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("Day = %v, want %v", got, want)
	}
}
