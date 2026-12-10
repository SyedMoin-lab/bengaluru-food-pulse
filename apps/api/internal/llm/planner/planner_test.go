package planner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/model"
)

func testRegions() []*model.Region {
	india, ka, blr, kor := int64(1), int64(2), int64(3), int64(4)
	return []*model.Region{
		{ID: india, Level: "country", Name: "India"},
		{ID: ka, Level: "state", Name: "Karnataka", ParentID: &india},
		{ID: blr, Level: "city", Name: "Bengaluru", ParentID: &ka, Aliases: []string{"Bangalore", "BLR"}},
		{ID: kor, Level: "locality", Name: "Koramangala", ParentID: &blr},
	}
}

var now = time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC) // 22:30 IST, 2026-12-09

func basePlan() map[string]any {
	return map[string]any{
		"platforms":        []string{"reddit", "youtube"},
		"region":           map[string]any{"level": "city", "name": "Bengaluru"},
		"queries":          []string{"best biryani bengaluru"},
		"subreddits":       []string{"bangalore"},
		"youtube_channels": []string{},
		"ig_accounts":      []string{},
		"hashtags":         []string{},
		"date_from":        nil,
		"limits":           map[string]any{"max_pages": 2, "max_items": 50},
	}
}

func raw(t *testing.T, mut func(map[string]any)) []byte {
	t.Helper()
	p := basePlan()
	if mut != nil {
		mut(p)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestValidateTable(t *testing.T) {
	cfg := config.Default()
	hashOn := config.Default()
	hashOn.Instagram.HashtagsEnabled = true
	type check func(t *testing.T, p Plan, v Validation)
	cases := []struct {
		name    string
		cfg     config.Config
		mut     func(map[string]any)
		wantErr string
		check   check
	}{
		{name: "ok", cfg: cfg, check: func(t *testing.T, p Plan, v Validation) {
			if p.Region.ID != 3 || p.Region.Name != "Bengaluru" || len(p.Subreddits) != 1 || len(v.Dropped) != 0 {
				t.Fatalf("%+v %+v", p, v)
			}
		}},
		{name: "platform allowlist", cfg: func() config.Config {
			c := config.Default()
			c.Planner.PlatformAllowlist = []string{"reddit"}
			return c
		}(), check: func(t *testing.T, p Plan, v Validation) {
			if len(p.Platforms) != 1 || p.Platforms[0] != "reddit" || len(p.Queries) != 0 || len(v.Dropped) != 2 {
				t.Fatalf("%+v %+v", p, v)
			}
		}},
		{name: "no allowed platform", cfg: func() config.Config {
			c := config.Default()
			c.Planner.PlatformAllowlist = []string{"instagram"}
			return c
		}(), wantErr: "no allowed platform"},
		{name: "schema rejects unknown platform", cfg: cfg, mut: func(p map[string]any) { p["platforms"] = []string{"twitter"} }, wantErr: "schema"},
		{name: "schema rejects extra field", cfg: cfg, mut: func(p map[string]any) { p["notes"] = "x" }, wantErr: "schema"},
		{name: "schema rejects missing field", cfg: cfg, mut: func(p map[string]any) { delete(p, "limits") }, wantErr: "schema"},
		{name: "region by alias, level corrected", cfg: cfg, mut: func(p map[string]any) {
			p["region"] = map[string]any{"level": "district", "name": "bangalore"}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if p.Region.ID != 3 || p.Region.Level != "city" || len(v.Corrected) != 1 {
				t.Fatalf("%+v %+v", p.Region, v)
			}
		}},
		{name: "unknown region lists valid ones", cfg: cfg, mut: func(p map[string]any) {
			p["region"] = map[string]any{"level": "city", "name": "Atlantis"}
		}, wantErr: "valid regions: India (country), Karnataka (state), Bengaluru (city), Koramangala (locality)"},
		{name: "limits clamped", cfg: cfg, mut: func(p map[string]any) {
			p["limits"] = map[string]any{"max_pages": 50, "max_items": 0}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if p.Limits.MaxPages != 3 || p.Limits.MaxItems != 200 || len(v.Clamped) != 2 {
				t.Fatalf("%+v %+v", p.Limits, v)
			}
		}},
		{name: "subreddits normalized and allowlisted", cfg: cfg, mut: func(p map[string]any) {
			p["subreddits"] = []string{"r/Bangalore", "/r/BangaloreFoodies/", "bangalore", "wallstreetbets", "bad name!"}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if strings.Join(p.Subreddits, ",") != "bangalore,bangalorefoodies" || len(v.Dropped) != 2 {
				t.Fatalf("%v %+v", p.Subreddits, v)
			}
		}},
		{name: "hashtags dropped when disabled", cfg: cfg, mut: func(p map[string]any) {
			p["platforms"] = []string{"instagram", "reddit"}
			p["hashtags"] = []string{"#BangaloreFood"}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if len(p.Hashtags) != 0 || len(v.Dropped) != 2 || v.Dropped[1].Field != "hashtags" { // query dropped (no youtube) + hashtag
				t.Fatalf("%+v %+v", p, v)
			}
		}},
		{name: "hashtags kept when enabled", cfg: hashOn, mut: func(p map[string]any) {
			p["platforms"] = []string{"instagram"}
			p["hashtags"] = []string{"#BangaloreFood"}
			p["queries"], p["subreddits"] = []string{}, []string{}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if strings.Join(p.Hashtags, ",") != "bangalorefood" {
				t.Fatalf("%+v %+v", p, v)
			}
		}},
		{name: "channel ids and ig usernames", cfg: cfg, mut: func(p map[string]any) {
			p["platforms"] = []string{"youtube", "instagram", "reddit"}
			p["youtube_channels"] = []string{"UC1234567890123456789012", "UCshort", "https://youtube.com/@x"}
			p["ig_accounts"] = []string{"@Food.Blr_1", "this-is-not-valid", strings.Repeat("a", 31)}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if strings.Join(p.YouTubeChannels, ",") != "UC1234567890123456789012" || strings.Join(p.IGAccounts, ",") != "food.blr_1" || len(v.Dropped) != 4 {
				t.Fatalf("%+v %+v", p, v)
			}
		}},
		{name: "queries capped", cfg: cfg, mut: func(p map[string]any) {
			p["queries"] = []string{"a", "b", "c", "d", "e", "f", "g"}
		}, check: func(t *testing.T, p Plan, v Validation) {
			if len(p.Queries) != 5 || len(v.Dropped) != 2 {
				t.Fatalf("%+v %+v", p.Queries, v)
			}
		}},
		{name: "date_from kept", cfg: cfg, mut: func(p map[string]any) { p["date_from"] = "2026-11-09" }, check: func(t *testing.T, p Plan, v Validation) {
			if p.DateFrom == nil || *p.DateFrom != "2026-11-09" || len(v.Clamped) != 0 {
				t.Fatalf("%v %+v", p.DateFrom, v)
			}
		}},
		{name: "date_from today ok", cfg: cfg, mut: func(p map[string]any) { p["date_from"] = "2026-12-09" }, check: func(t *testing.T, p Plan, v Validation) {
			if p.DateFrom == nil || *p.DateFrom != "2026-12-09" {
				t.Fatalf("%v", p.DateFrom)
			}
		}},
		{name: "date_from clamped to lookback", cfg: cfg, mut: func(p map[string]any) { p["date_from"] = "2025-01-01" }, check: func(t *testing.T, p Plan, v Validation) {
			if p.DateFrom == nil || *p.DateFrom != "2026-09-10" || len(v.Clamped) != 1 {
				t.Fatalf("%v %+v", p.DateFrom, v)
			}
		}},
		{name: "date_from in the future", cfg: cfg, mut: func(p map[string]any) { p["date_from"] = "2026-12-10" }, wantErr: "future"},
		{name: "date_from garbage", cfg: cfg, mut: func(p map[string]any) { p["date_from"] = "last week" }, wantErr: "YYYY-MM-DD"},
		{name: "nothing left", cfg: cfg, mut: func(p map[string]any) {
			p["queries"], p["subreddits"] = []string{}, []string{"wallstreetbets"}
		}, wantErr: "no crawlable targets"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, v, err := Validate(tc.cfg, testRegions(), raw(t, tc.mut), now)
			if tc.wantErr != "" {
				var ip *InvalidPlanError
				if !errors.As(err, &ip) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, p, v)
		})
	}
}

func TestHashIsCanonical(t *testing.T) {
	p, _, err := Validate(config.Default(), testRegions(), raw(t, nil), now)
	if err != nil {
		t.Fatal(err)
	}
	h1, _ := Hash(p)
	b, _ := json.Marshal(p)
	// Reordered keys and whitespace (as jsonb returns them) hash the same.
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	pretty, _ := json.MarshalIndent(m, "", "   ")
	h2, _ := Hash(json.RawMessage(pretty))
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("hash %s vs %s", h1, h2)
	}
	p.Limits.MaxItems++
	if h3, _ := Hash(p); h3 == h1 {
		t.Fatal("hash ignores content")
	}
}

type fakeCompleter struct {
	provider string
	out      string
	err      error
	reqs     []llm.JSONRequest
}

func (f *fakeCompleter) Provider() string { return f.provider }
func (f *fakeCompleter) Model() string    { return f.provider + "-model" }
func (f *fakeCompleter) CompleteJSON(_ context.Context, r llm.JSONRequest) (llm.JSONResponse, error) {
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return llm.JSONResponse{}, f.err
	}
	return llm.JSONResponse{Output: json.RawMessage(f.out), Provider: f.provider, Model: f.Model(), CostUSD: 0.001}, nil
}

func TestCompleteFallsThrough(t *testing.T) {
	budget := &fakeCompleter{provider: "claude", err: llm.ErrBudgetExhausted}
	off := &fakeCompleter{provider: "other", err: llm.ErrNotConfigured}
	ok := &fakeCompleter{provider: "ollama", out: `{}`}
	p := &Planner{Completers: []llm.JSONCompleter{budget, off, ok}, Cfg: config.Default()}
	resp, attempts, err := p.Complete(context.Background(), Request{UserRequest: "biryani in HSR", Today: "2026-12-09", Regions: testRegions(), RunID: 7})
	if err != nil || resp.Provider != "ollama" || len(attempts) != 3 {
		t.Fatalf("resp %+v attempts %+v err %v", resp, attempts, err)
	}
	r := ok.reqs[0]
	in, _ := json.Marshal(r.Input)
	if r.PromptID != "plan_v1" || len(r.PromptSHA) != 64 || r.Untrusted != "" || r.Purpose != llm.PurposePlan || r.RunID == nil || *r.RunID != 7 ||
		r.MaxTokens != 800 || !strings.Contains(r.System, "Koramangala") || !strings.Contains(r.System, "bangalorefoodies") ||
		!strings.Contains(r.System, `"hashtags_enabled": false`) || string(in) != `{"today":"2026-12-09","user_request":"biryani in HSR"}` {
		t.Fatalf("request %+v input %s", r, in)
	}
	if strings.Contains(r.System, "biryani in HSR") {
		t.Fatal("user request leaked into System")
	}

	p.Completers = []llm.JSONCompleter{budget}
	if _, _, err := p.Complete(context.Background(), Request{}); !errors.Is(err, ErrBudget) {
		t.Fatalf("budget err %v", err)
	}
	p.Completers = nil
	if _, _, err := p.Complete(context.Background(), Request{}); !errors.Is(err, ErrNoCompleter) {
		t.Fatalf("none err %v", err)
	}
	bad := &fakeCompleter{provider: "claude", err: llm.ErrInvalidOutput}
	p.Completers = []llm.JSONCompleter{bad, ok}
	if _, _, err := p.Complete(context.Background(), Request{}); !errors.Is(err, llm.ErrInvalidOutput) {
		t.Fatalf("invalid output err %v", err)
	}
}

func TestEstimate(t *testing.T) {
	cfg := config.Default()
	p := Plan{Platforms: []string{"instagram", "reddit", "youtube"}, Queries: []string{"a", "b"}, Subreddits: []string{"bangalore"},
		YouTubeChannels: []string{"UC1234567890123456789012"}, IGAccounts: []string{"x"}, Hashtags: []string{"y"}, Limits: Limits{MaxPages: 2, MaxItems: 10}}
	e := Estimate(cfg, p, &Price{Model: EstimateModel, InputPerMTok: 0.1, OutputPerMTok: 0.5}, 0.002)
	if e.ArcticShiftRequests != 2 || e.YouTubeSearchCalls != 4 || e.YouTubeUnits != 404 || e.InstagramCalls != 5 || e.ExpectedItems != 60 ||
		e.LLMExtractionUSD == nil || len(e.BlockedPlatforms) != 2 || e.PlannerCostUSD != 0.002 {
		t.Fatalf("%+v", e)
	}
	want := (float64(6000/4+600)*0.1 + 200*0.5) / 1e6
	if *e.LLMPerItemUSD != want {
		t.Fatalf("per item %v want %v", *e.LLMPerItemUSD, want)
	}
}
