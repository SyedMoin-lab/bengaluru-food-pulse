// Package planner turns an operator's natural-language request into a
// validated crawl plan. It asks a JSON completer (Claude first, then
// fallbacks) for a CrawlPlan, validates it against a JSON schema, then
// applies the server's own rules: platform allowlist, region resolution
// against the regions table, limit clamps, date bounds, subreddit allowlist,
// hashtag flag and id formats. Scraped text never reaches the planner.
package planner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/model"
	"food-pulse/api/prompts"
)

// PromptID is the planner prompt in use.
const PromptID = "plan_v1"

// ExtraCompletersKey is the jobs.Deps.Extra / api.Server.Extra key holding the
// planner's completers ([]llm.JSONCompleter, tried in order). Set it in
// cmd/server/wire.go:
//
//	deps.Extra[planner.ExtraCompletersKey] = []llm.JSONCompleter{claudeClient, ollamaClient}
const ExtraCompletersKey = "planner.completers"

// CompletersFrom reads the completer list from an Extra map (nil when unset).
func CompletersFrom(extra map[string]any) []llm.JSONCompleter {
	cs, _ := extra[ExtraCompletersKey].([]llm.JSONCompleter)
	var out []llm.JSONCompleter
	for _, c := range cs {
		if c != nil {
			out = append(out, c)
		}
	}
	return out
}

// RawPlan is what the model returns (validated by Schema).
type RawPlan struct {
	Platforms       []string  `json:"platforms"`
	Region          RawRegion `json:"region"`
	Queries         []string  `json:"queries"`
	Subreddits      []string  `json:"subreddits"`
	YouTubeChannels []string  `json:"youtube_channels"`
	IGAccounts      []string  `json:"ig_accounts"`
	Hashtags        []string  `json:"hashtags"`
	DateFrom        *string   `json:"date_from"`
	Limits          Limits    `json:"limits"`
}

// RawRegion is the region as the model named it.
type RawRegion struct {
	Level string `json:"level"`
	Name  string `json:"name"`
}

// Limits are per-target limits.
type Limits struct {
	MaxPages int `json:"max_pages"`
	MaxItems int `json:"max_items"`
}

// Plan is the validated plan stored in crawl_runs.plan.
type Plan struct {
	Platforms       []string `json:"platforms"`
	Region          Region   `json:"region"`
	Queries         []string `json:"queries"`
	Subreddits      []string `json:"subreddits"`
	YouTubeChannels []string `json:"youtube_channels"`
	IGAccounts      []string `json:"ig_accounts"`
	Hashtags        []string `json:"hashtags"`
	DateFrom        *string  `json:"date_from"` // YYYY-MM-DD (IST day) or null
	Limits          Limits   `json:"limits"`
}

// Region is a region resolved against the regions table.
type Region struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Level string `json:"level"`
}

// Target counts how many targets the plan creates.
func (p Plan) Targets() int {
	return len(p.Queries) + len(p.Subreddits) + len(p.YouTubeChannels) + len(p.IGAccounts) + len(p.Hashtags)
}

// DateFromTime parses DateFrom as the start of that day in loc.
func (p Plan) DateFromTime(loc *time.Location) (*time.Time, error) {
	if p.DateFrom == nil {
		return nil, nil
	}
	t, err := time.ParseInLocation("2006-01-02", *p.DateFrom, loc)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// Hash is sha256 hex of the plan's canonical JSON (sorted keys, no spaces).
func Hash(v any) (string, error) {
	b, err := Canonical(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Canonical marshals v with object keys sorted at every level (round-trip
// through map[string]any, which encoding/json writes in key order).
func Canonical(v any) ([]byte, error) {
	var b []byte
	switch x := v.(type) {
	case json.RawMessage:
		b = x
	case []byte:
		b = x
	default:
		var err error
		if b, err = json.Marshal(v); err != nil {
			return nil, err
		}
	}
	var generic any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	return json.Marshal(generic)
}

// Errors the API maps to status codes.
var (
	// ErrNoCompleter: no completer configured, or every one reported
	// llm.ErrNotConfigured (503).
	ErrNoCompleter = errors.New("no planner LLM is configured")
	// ErrBudget: no completer answered and at least one reported
	// llm.ErrBudgetExhausted or llm.ErrSpendLimit (503).
	ErrBudget = errors.New("LLM budget exhausted for the planner")
)

// Attempt records one completer call.
type Attempt struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Error    string `json:"error,omitempty"`
}

// Planner calls completers in order.
type Planner struct {
	Completers []llm.JSONCompleter
	Cfg        config.Config
	Log        *slog.Logger
}

// Request is one planning call.
type Request struct {
	UserRequest string
	Today       string // IST date YYYY-MM-DD
	Regions     []*model.Region
	RunID       int64
}

// BuildRequest assembles the llm.JSONRequest: the prompt template plus the
// trusted context goes in System; the user's request and today's date go in
// Input; Untrusted stays empty.
func (p *Planner) BuildRequest(r Request) (llm.JSONRequest, error) {
	pr, err := prompts.Get(PromptID)
	if err != nil {
		return llm.JSONRequest{}, err
	}
	type regionCtx struct {
		Name    string   `json:"name"`
		Level   string   `json:"level"`
		Aliases []string `json:"aliases,omitempty"`
	}
	regions := make([]regionCtx, 0, len(r.Regions))
	for _, rg := range r.Regions {
		regions = append(regions, regionCtx{Name: rg.Name, Level: rg.Level, Aliases: rg.Aliases})
	}
	trusted := map[string]any{
		"allowed_platforms":    p.Cfg.Planner.PlatformAllowlist,
		"regions":              regions,
		"subreddit_allowlist":  p.Cfg.Planner.SubredditAllowlist,
		"hashtags_enabled":     p.Cfg.Instagram.HashtagsEnabled,
		"max_queries":          p.Cfg.Planner.MaxQueries,
		"max_targets_per_kind": p.Cfg.Planner.MaxTargetsPerKind,
		"max_pages_per_target": p.Cfg.Planner.MaxPagesPerTarget,
		"max_items_per_target": p.Cfg.Planner.MaxItemsPerTarget,
		"max_lookback_days":    int(p.Cfg.Planner.MaxLookback.Hours() / 24),
	}
	tb, err := json.MarshalIndent(trusted, "", "  ")
	if err != nil {
		return llm.JSONRequest{}, err
	}
	runID := r.RunID
	return llm.JSONRequest{
		PromptID:  PromptID,
		PromptSHA: pr.SHA256,
		System:    pr.Text + "\n## Trusted context (from the server, not the user)\n\n```json\n" + string(tb) + "\n```\n",
		Input:     map[string]string{"user_request": r.UserRequest, "today": r.Today},
		Untrusted: "",
		Schema:    Schema,
		MaxTokens: p.Cfg.LLM.PlanMaxTokens,
		Purpose:   llm.PurposePlan,
		RunID:     &runID,
	}, nil
}

// Complete tries each completer in order. llm.ErrBudgetExhausted,
// llm.ErrSpendLimit and llm.ErrNotConfigured fall through to the next
// completer (a spend-limit error is never retried on the same provider, but
// the free local fallback may still answer); any other error stops and is
// returned.
func (p *Planner) Complete(ctx context.Context, r Request) (llm.JSONResponse, []Attempt, error) {
	req, err := p.BuildRequest(r)
	if err != nil {
		return llm.JSONResponse{}, nil, err
	}
	var attempts []Attempt
	budget := false
	for _, c := range p.Completers {
		if c == nil {
			continue
		}
		resp, err := c.CompleteJSON(ctx, req)
		a := Attempt{Provider: c.Provider(), Model: c.Model()}
		if err == nil {
			attempts = append(attempts, a)
			return resp, attempts, nil
		}
		a.Error = err.Error()
		attempts = append(attempts, a)
		if p.Log != nil {
			p.Log.Warn("planner completer failed", "run_id", r.RunID, "provider", a.Provider, "model", a.Model, "err", err)
		}
		switch {
		case errors.Is(err, llm.ErrBudgetExhausted), errors.Is(err, llm.ErrSpendLimit):
			budget = true
			continue
		case errors.Is(err, llm.ErrNotConfigured):
			continue
		default:
			return llm.JSONResponse{}, attempts, fmt.Errorf("%s planner call: %w", a.Provider, err)
		}
	}
	if budget {
		return llm.JSONResponse{}, attempts, ErrBudget
	}
	return llm.JSONResponse{}, attempts, ErrNoCompleter
}

// SetCompleters stores the planner's completers (tried in order) in an Extra
// map. One call in cmd/server/wire.go enables POST /api/prompts/plan.
func SetCompleters(extra map[string]any, cs ...llm.JSONCompleter) {
	extra[ExtraCompletersKey] = cs
}
