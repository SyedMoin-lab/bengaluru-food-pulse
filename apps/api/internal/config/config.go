// Package config loads settings from environment variables (and .env files)
// plus an optional config.yaml for limits, cadence, allowlists and weights.
//
// Precedence: real environment > .env files > config.yaml > Default().
// Secrets only ever come from the environment, never from config.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Asia/Kolkata must resolve on machines without a zoneinfo db

	"github.com/goccy/go-yaml"
	"github.com/joho/godotenv"
)

// Duration is a time.Duration that reads "3s", "20m", "48h" from YAML.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(strings.TrimSpace(string(b)))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// D is a shorthand constructor used in defaults and tests.
func D(v time.Duration) Duration { return Duration{v} }

// Env holds values that come only from the environment. Secrets live here.
type Env struct {
	DatabaseURL         string
	TestDatabaseURL     string
	HTTPAddr            string
	YouTubeAPIKey       string
	MetaAccessToken     string
	IGBusinessAccountID string
	AnthropicAPIKey     string
	OllamaURL           string
	OllamaModel         string
	AuthorHashSalt      string
	LLMDailyCapUSD      float64
	ContactEmail        string
	TZ                  string
	SeedOnStart         bool
}

type Config struct {
	Env Env `yaml:"-"`

	Schedule    Schedule    `yaml:"schedule"`
	ArcticShift ArcticShift `yaml:"arctic_shift"`
	YouTube     YouTube     `yaml:"youtube"`
	Instagram   Instagram   `yaml:"instagram"`
	Incremental Incremental `yaml:"incremental"`
	Queues      Queues      `yaml:"queues"`
	Priorities  Priorities  `yaml:"priorities"`
	Planner     Planner     `yaml:"planner"`
	Confidence  Confidence  `yaml:"confidence"`
	LLM         LLM         `yaml:"llm"`
	Dedup       Dedup       `yaml:"dedup"`
	ImageProxy  ImageProxy  `yaml:"image_proxy"`
}

// Schedule: Mon/Wed/Fri 06:00 IST plus Reddit polling.
type Schedule struct {
	Timezone        string   `yaml:"timezone"`
	Days            []string `yaml:"days"` // mon..sun
	At              string   `yaml:"at"`   // HH:MM local
	RedditPollEvery Duration `yaml:"reddit_poll_every"`
	CatchUpOnStart  bool     `yaml:"catch_up_on_start"`
	Enabled         bool     `yaml:"enabled"`
}

type ArcticShift struct {
	BaseURL             string     `yaml:"base_url"`
	MinInterval         Duration   `yaml:"min_interval"` // 3s between requests
	MaxJitter           Duration   `yaml:"max_jitter"`   // plus 0-2s
	PerMinute           int        `yaml:"per_minute"`   // 15
	DailyCap            int        `yaml:"daily_cap"`    // 2000 requests per IST day
	PageLimit           int        `yaml:"page_limit"`   // limit=100
	CommentTreesPerDay  int        `yaml:"comment_trees_per_day"`
	RefetchAfter        Duration   `yaml:"refetch_after"` // 48h final-score refetch
	RequestTimeout      Duration   `yaml:"request_timeout"`
	RateLimitPenalty    Duration   `yaml:"rate_limit_penalty"` // halve the rate for this long after a 429
	Backoff             []Duration `yaml:"backoff"`            // 30s, 2m, 8m on 403/5xx
	FailuresBeforePause int        `yaml:"failures_before_pause"`
	PauseFor            Duration   `yaml:"pause_for"`
	PausesBeforeStop    int        `yaml:"pauses_before_stop"`
}

type YouTube struct {
	BaseURL              string   `yaml:"base_url"`
	DailyUnits           int      `yaml:"daily_units"`          // 10,000
	SearchCallsPerDay    int      `yaml:"search_calls_per_day"` // 100
	CommentPagesPerVideo int      `yaml:"comment_pages_per_video"`
	RefreshAfter         Duration `yaml:"refresh_after"` // refresh before the 30-day limit
	MaxDataAge           Duration `yaml:"max_data_age"`  // 30 days: delete what cannot be refreshed
}

type Instagram struct {
	GraphBaseURL    string `yaml:"graph_base_url"`
	GraphVersion    string `yaml:"graph_version"`
	CallsPerHour    int    `yaml:"calls_per_hour"`
	HashtagsEnabled bool   `yaml:"hashtags_enabled"` // needs Meta App Review; off by default
	MediaLimit      int    `yaml:"media_limit"`
}

type Incremental struct {
	Overlap           Duration `yaml:"overlap"`              // watermark minus 1h on chronological feeds
	SearchMinNewRatio float64  `yaml:"search_min_new_ratio"` // 0.10
	SearchLowPages    int      `yaml:"search_low_pages"`     // stop after 2 such pages
	// InitialLookback is how far back a target's first run starts when it
	// has no watermark and the run gives no date_from (phase 2).
	InitialLookback Duration `yaml:"initial_lookback"`
}

type Queues struct {
	FetchYouTube   int `yaml:"fetch_youtube"`
	FetchInstagram int `yaml:"fetch_instagram"`
	FetchReddit    int `yaml:"fetch_reddit"`
	Process        int `yaml:"process"`
	EnrichLLM      int `yaml:"enrich_llm"`
	EnrichLLMBatch int `yaml:"enrich_llm_batch"`
	Maintenance    int `yaml:"maintenance"`
}

type Priorities struct {
	Prompt   int `yaml:"prompt"`
	Schedule int `yaml:"schedule"`
	Backfill int `yaml:"backfill"`
}

type Planner struct {
	PlatformAllowlist  []string `yaml:"platform_allowlist"`
	SubredditAllowlist []string `yaml:"subreddit_allowlist"`
	MaxQueries         int      `yaml:"max_queries"`
	MaxTargetsPerKind  int      `yaml:"max_targets_per_kind"`
	MaxPagesPerTarget  int      `yaml:"max_pages_per_target"`
	MaxItemsPerTarget  int      `yaml:"max_items_per_target"`
	MaxLookback        Duration `yaml:"max_lookback"`
	RunCapUSD          float64  `yaml:"run_cap_usd"`
}

// Confidence: logistic combination; weights live here so they can be refit.
type Confidence struct {
	Priors               map[string]float64 `yaml:"priors"`
	Weights              ConfidenceWeights  `yaml:"weights"`
	ApproveAt            float64            `yaml:"approve_at"`
	ReviewAt             float64            `yaml:"review_at"`
	MinTrigramSimilarity float64            `yaml:"min_trigram_similarity"`
}

type ConfidenceWeights struct {
	Bias       float64 `yaml:"bias"`
	Prior      float64 `yaml:"prior"`      // applied to logit(method prior)
	Similarity float64 `yaml:"similarity"` // applied to (similarity - 0.5)
	Region     float64 `yaml:"region"`     // applied to region evidence strength 0..1
	Sources    float64 `yaml:"sources"`    // applied to ln(1+source_count)
	Agreement  float64 `yaml:"agreement"`  // applied when two methods agree (0 or 1)
}

type LLM struct {
	ClaudeModel           string   `yaml:"claude_model"`
	ExtractMaxTokens      int      `yaml:"extract_max_tokens"`
	PlanMaxTokens         int      `yaml:"plan_max_tokens"`
	OllamaTimeout         Duration `yaml:"ollama_timeout"`
	ClaudeTimeout         Duration `yaml:"claude_timeout"`
	OllamaLowConfidence   float64  `yaml:"ollama_low_confidence"`
	HighValueMinScore     int      `yaml:"high_value_min_score"`
	CalibrationSampleRate float64  `yaml:"calibration_sample_rate"`
	ReservationTTL        Duration `yaml:"reservation_ttl"`
	BatchPollEvery        Duration `yaml:"batch_poll_every"`
	BatchMinItems         int      `yaml:"batch_min_items"`
	MaxInputChars         int      `yaml:"max_input_chars"`
}

type Dedup struct {
	MaxHamming          int     `yaml:"max_hamming"`           // 3
	ShortTextWords      int     `yaml:"short_text_words"`      // 50
	ShortTextSimilarity float64 `yaml:"short_text_similarity"` // 0.9
}

type ImageProxy struct {
	AllowedHostSuffixes []string `yaml:"allowed_host_suffixes"`
	MaxBytes            int64    `yaml:"max_bytes"`
	// AllowRedditHosts gates the i.redd.it / preview.redd.it entries above.
	// Off by default: the project rule is that the server never sends a
	// request to a Reddit domain. Turning it on is the owner's decision.
	AllowRedditHosts bool `yaml:"allow_reddit_hosts"`
}

// Default returns a complete configuration. config.yaml only overrides it.
func Default() Config {
	return Config{
		Schedule: Schedule{
			Timezone:        "Asia/Kolkata",
			Days:            []string{"mon", "wed", "fri"},
			At:              "06:00",
			RedditPollEvery: D(20 * time.Minute),
			CatchUpOnStart:  true,
			Enabled:         true,
		},
		ArcticShift: ArcticShift{
			BaseURL:             "https://arctic-shift.photon-reddit.com",
			MinInterval:         D(3 * time.Second),
			MaxJitter:           D(2 * time.Second),
			PerMinute:           15,
			DailyCap:            2000,
			PageLimit:           100,
			CommentTreesPerDay:  300,
			RefetchAfter:        D(48 * time.Hour),
			RequestTimeout:      D(60 * time.Second),
			RateLimitPenalty:    D(time.Hour),
			Backoff:             []Duration{D(30 * time.Second), D(2 * time.Minute), D(8 * time.Minute)},
			FailuresBeforePause: 3,
			PauseFor:            D(30 * time.Minute),
			PausesBeforeStop:    3,
		},
		YouTube: YouTube{
			BaseURL:              "https://www.googleapis.com/youtube/v3",
			DailyUnits:           10000,
			SearchCallsPerDay:    100,
			CommentPagesPerVideo: 1,
			RefreshAfter:         D(25 * 24 * time.Hour),
			MaxDataAge:           D(30 * 24 * time.Hour),
		},
		Instagram: Instagram{
			GraphBaseURL:    "https://graph.facebook.com",
			GraphVersion:    "", // set from Meta's docs by the connector; see config.yaml
			CallsPerHour:    200,
			HashtagsEnabled: false,
			MediaLimit:      25,
		},
		Incremental: Incremental{
			Overlap:           D(time.Hour),
			SearchMinNewRatio: 0.10,
			SearchLowPages:    2,
			InitialLookback:   D(7 * 24 * time.Hour),
		},
		Queues: Queues{
			FetchYouTube:   2,
			FetchInstagram: 1,
			FetchReddit:    1,
			Process:        8,
			EnrichLLM:      1,
			EnrichLLMBatch: 1,
			Maintenance:    1,
		},
		Priorities: Priorities{Prompt: 1, Schedule: 3, Backfill: 4},
		Planner: Planner{
			PlatformAllowlist:  []string{"youtube", "instagram", "reddit"},
			SubredditAllowlist: []string{"bangalore", "bangalorefoodies", "hyderabad", "chennai", "india", "indianfood", "hyderabadfood", "chennaifood", "mumbai", "delhi", "pune", "kolkata"},
			MaxQueries:         5,
			MaxTargetsPerKind:  10,
			MaxPagesPerTarget:  3,
			MaxItemsPerTarget:  200,
			MaxLookback:        D(90 * 24 * time.Hour),
			RunCapUSD:          0.10,
		},
		Confidence: Confidence{
			Priors: map[string]float64{
				"manual":  0.99,
				"alias":   0.90,
				"claude":  0.85,
				"ollama":  0.70,
				"trigram": 0.60,
			},
			Weights: ConfidenceWeights{
				Bias:       0.0,
				Prior:      1.0,
				Similarity: 2.0,
				Region:     0.6,
				Sources:    0.35,
				Agreement:  0.8,
			},
			ApproveAt:            0.85,
			ReviewAt:             0.50,
			MinTrigramSimilarity: 0.45,
		},
		LLM: LLM{
			ClaudeModel:           "claude-haiku-5-5",
			ExtractMaxTokens:      200,
			PlanMaxTokens:         800,
			OllamaTimeout:         D(180 * time.Second),
			ClaudeTimeout:         D(60 * time.Second),
			OllamaLowConfidence:   0.60,
			HighValueMinScore:     500,
			CalibrationSampleRate: 0.02,
			ReservationTTL:        D(30 * time.Minute),
			BatchPollEvery:        D(2 * time.Minute),
			BatchMinItems:         5,
			MaxInputChars:         6000,
		},
		Dedup: Dedup{MaxHamming: 3, ShortTextWords: 50, ShortTextSimilarity: 0.9},
		ImageProxy: ImageProxy{
			AllowedHostSuffixes: []string{"ytimg.com", "cdninstagram.com", "fbcdn.net", "i.redd.it", "preview.redd.it"},
			MaxBytes:            5 << 20,
		},
	}
}

// Load reads .env files, the environment and config.yaml (if found).
// configPath may be empty: then CONFIG_PATH, ./config.yaml and apps/api/config.yaml are tried.
func Load(configPath string) (Config, error) {
	loadDotEnv()
	cfg := Default()

	path := firstExisting(configPath, os.Getenv("CONFIG_PATH"), "config.yaml", filepath.Join("apps", "api", "config.yaml"))
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read %s: %w", path, err)
		}
		if err := yaml.Unmarshal(b, &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", path, err)
		}
	}

	env, err := readEnv()
	if err != nil {
		return cfg, err
	}
	cfg.Env = env
	if env.TZ != "" {
		cfg.Schedule.Timezone = env.TZ
	}
	// SCHEDULE_ENABLED=false turns off the Mon/Wed/Fri schedule, the Reddit
	// poll and the startup catch-up (for controlled manual runs).
	if v, ok := os.LookupEnv("SCHEDULE_ENABLED"); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("SCHEDULE_ENABLED=%q: %w", v, err)
		}
		cfg.Schedule.Enabled = b
	}
	return cfg, cfg.Validate()
}

// Validate checks the values the rest of the code relies on.
func (c Config) Validate() error {
	var errs []error
	if _, err := time.LoadLocation(c.Schedule.Timezone); err != nil {
		errs = append(errs, fmt.Errorf("schedule.timezone: %w", err))
	}
	if _, err := time.Parse("15:04", c.Schedule.At); err != nil {
		errs = append(errs, fmt.Errorf("schedule.at must be HH:MM: %w", err))
	}
	if c.ArcticShift.PageLimit < 1 || c.ArcticShift.PageLimit > 100 {
		errs = append(errs, errors.New("arctic_shift.page_limit must be 1..100"))
	}
	if c.Confidence.ReviewAt >= c.Confidence.ApproveAt {
		errs = append(errs, errors.New("confidence.review_at must be below approve_at"))
	}
	if c.Env.LLMDailyCapUSD < 0 {
		errs = append(errs, errors.New("LLM_DAILY_CAP_USD must be >= 0"))
	}
	return errors.Join(errs...)
}

// Location returns the scheduling time zone (Asia/Kolkata by default).
func (c Config) Location() *time.Location {
	loc, err := time.LoadLocation(c.Schedule.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// Day returns the calendar day of t in the configured zone, as midnight UTC,
// which is how pgx sends a Go time to a Postgres date column.
func (c Config) Day(t time.Time) time.Time {
	y, m, d := t.In(c.Location()).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func readEnv() (Env, error) {
	e := Env{
		DatabaseURL:         os.Getenv("DATABASE_URL"),
		TestDatabaseURL:     os.Getenv("TEST_DATABASE_URL"),
		HTTPAddr:            getenv("HTTP_ADDR", ":8080"),
		YouTubeAPIKey:       os.Getenv("YOUTUBE_API_KEY"),
		MetaAccessToken:     os.Getenv("META_ACCESS_TOKEN"),
		IGBusinessAccountID: os.Getenv("IG_BUSINESS_ACCOUNT_ID"),
		AnthropicAPIKey:     os.Getenv("ANTHROPIC_API_KEY"),
		OllamaURL:           getenvKeepEmpty("OLLAMA_URL", "http://localhost:11434"),
		OllamaModel:         getenv("OLLAMA_MODEL", "qwen2.5:3b"),
		AuthorHashSalt:      os.Getenv("AUTHOR_HASH_SALT"),
		ContactEmail:        os.Getenv("CONTACT_EMAIL"),
		TZ:                  os.Getenv("TZ"),
		SeedOnStart:         getenv("SEED_ON_START", "true") != "false",
	}
	capStr := getenv("LLM_DAILY_CAP_USD", "0.50")
	v, err := strconv.ParseFloat(capStr, 64)
	if err != nil {
		return e, fmt.Errorf("LLM_DAILY_CAP_USD=%q: %w", capStr, err)
	}
	e.LLMDailyCapUSD = v
	if e.DatabaseURL == "" {
		return e, errors.New("DATABASE_URL is required (see .env.example)")
	}
	return e, nil
}

func getenv(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

// getenvKeepEmpty is getenv, except that a variable set to "" stays empty:
// OLLAMA_URL= turns the Ollama tier off, while an unset one uses the default.
func getenvKeepEmpty(k, def string) string {
	if v, ok := os.LookupEnv(k); ok {
		return strings.TrimSpace(v)
	}
	return def
}

// loadDotEnv loads .env from the working directory and up to two parents
// (so `go run` from apps/api finds the repo-root .env). Existing variables win.
func loadDotEnv() {
	dir, err := os.Getwd()
	if err != nil {
		return
	}
	for range 3 {
		p := filepath.Join(dir, ".env")
		if _, err := os.Stat(p); err == nil {
			_ = godotenv.Load(p)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
