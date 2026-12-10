package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/llm/planner"
)

type fakeCompleter struct {
	out  string
	err  error
	reqs []llm.JSONRequest
}

func (f *fakeCompleter) Provider() string { return "fake" }
func (f *fakeCompleter) Model() string    { return "fake-1" }
func (f *fakeCompleter) CompleteJSON(_ context.Context, r llm.JSONRequest) (llm.JSONResponse, error) {
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return llm.JSONResponse{}, f.err
	}
	return llm.JSONResponse{Output: json.RawMessage(f.out), Provider: "fake", Model: "fake-1", CostUSD: 0.0021}, nil
}

const goodPlan = `{
  "platforms": ["reddit", "youtube"],
  "region": {"level": "locality", "name": "Koramangala"},
  "queries": ["best biryani koramangala"],
  "subreddits": ["r/Bangalore", "bangalorefoodies", "wallstreetbets"],
  "youtube_channels": ["UC1234567890123456789012"],
  "ig_accounts": [],
  "hashtags": [],
  "date_from": "2026-11-01",
  "limits": {"max_pages": 9, "max_items": 40}
}`

func withCompleters(cs ...llm.JSONCompleter) func(*Server) {
	return func(s *Server) {
		s.Extra = map[string]any{planner.ExtraCompletersKey: cs}
		s.Now = func() time.Time { return time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC) }
	}
}

type planResp struct {
	Error string `json:"error"`
	RunID int64  `json:"run_id"`
	Run   struct {
		ID      int64  `json:"id"`
		Status  string `json:"status"`
		Trigger string `json:"trigger"`
	} `json:"run"`
	Plan       planner.Plan       `json:"plan"`
	PlanHash   string             `json:"plan_hash"`
	Validation planner.Validation `json:"validation"`
	Estimates  planner.Estimates  `json:"estimates"`
	Details    []FieldError       `json:"details"`
}

func TestPlanApproveEndToEnd(t *testing.T) {
	fc := &fakeCompleter{out: goodPlan}
	e := newEnv(t, true, withCompleters(fc))
	// The seeded subreddit targets (bangalore, bangalorefoodies) are reused, not duplicated.

	var p planResp
	if st := e.do("POST", "/api/prompts/plan", map[string]any{"prompt": "Biryani spots in Koramangala since November"}, &p); st != http.StatusCreated {
		t.Fatalf("plan status %d %+v", st, p)
	}
	if p.Run.Status != "draft" || p.Run.Trigger != "prompt" || len(p.PlanHash) != 64 {
		t.Fatalf("draft %+v", p)
	}
	if len(fc.reqs) != 1 || fc.reqs[0].RunID == nil || *fc.reqs[0].RunID != p.Run.ID || fc.reqs[0].Untrusted != "" || fc.reqs[0].PromptID != "plan_v1" {
		t.Fatalf("completer request %+v", fc.reqs)
	}
	if p.Plan.Region.Name != "Koramangala" || len(p.Plan.Subreddits) != 2 || p.Plan.Limits.MaxPages != 3 || len(p.Validation.Dropped) != 1 || len(p.Validation.Clamped) != 1 {
		t.Fatalf("plan %+v validation %+v", p.Plan, p.Validation)
	}
	es := p.Estimates
	if es.ArcticShiftRequests != 6 || es.YouTubeSearchCalls != 3 || es.YouTubeUnits != 306 || es.ExpectedItems != 160 ||
		es.LLMExtractionUSD == nil || es.PlannerCostUSD != 0.0021 || len(es.BlockedPlatforms) != 1 {
		t.Fatalf("estimates %+v", es)
	}
	var promptID, sha, hash string
	var capUSD float64
	if err := e.pool.QueryRow(e.ctx, `SELECT prompt_id, prompt_sha256, plan_hash, llm_cap_usd::float8 FROM crawl_runs WHERE id = $1`, p.Run.ID).
		Scan(&promptID, &sha, &hash, &capUSD); err != nil || promptID != "plan_v1" || len(sha) != 64 || hash != p.PlanHash || capUSD != 0.10 {
		t.Fatalf("run row %s %s %s %v %v", promptID, sha, hash, capUSD, err)
	}

	var a struct {
		Run struct {
			Status     string     `json:"status"`
			ApprovedAt *time.Time `json:"approved_at"`
		} `json:"run"`
		Targets []struct {
			Target struct {
				ID       int64  `json:"id"`
				Kind     string `json:"kind"`
				Value    string `json:"value"`
				Enabled  bool   `json:"enabled"`
				RegionID *int64 `json:"region_id"`
			} `json:"target"`
			Created bool `json:"created"`
		} `json:"targets"`
		Enqueued   int `json:"enqueued"`
		Duplicates int `json:"duplicates"`
	}
	if st := e.do("POST", "/api/prompts/"+itoa(p.Run.ID)+"/approve", nil, &a); st != http.StatusAccepted {
		t.Fatalf("approve status %d", st)
	}
	if a.Run.Status != "running" || a.Run.ApprovedAt == nil || len(a.Targets) != 4 || a.Enqueued != 4 {
		t.Fatalf("approve %+v", a)
	}
	created := 0
	for _, tg := range a.Targets {
		if tg.Created {
			created++
			if tg.Target.Enabled || tg.Target.RegionID == nil {
				t.Fatalf("new target should be disabled with a region: %+v", tg)
			}
		} else if tg.Target.Value != "bangalore" && tg.Target.Value != "bangalorefoodies" {
			t.Fatalf("reused target %+v", tg)
		}
	}
	if created != 2 {
		t.Fatalf("created %d", created)
	}
	var riverJobs, crawlJobs int
	var dateFrom string
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*), min(args->>'date_from') FROM river_job WHERE kind = 'fetch_target' AND (args->>'run_id')::bigint = $1`, p.Run.ID).Scan(&riverJobs, &dateFrom)
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM crawl_jobs WHERE run_id = $1`, p.Run.ID).Scan(&crawlJobs)
	if riverJobs != 4 || crawlJobs != 4 || dateFrom == "" {
		t.Fatalf("river %d crawl %d date_from %q", riverJobs, crawlJobs, dateFrom)
	}
	if st := e.do("POST", "/api/prompts/"+itoa(p.Run.ID)+"/approve", nil, nil); st != http.StatusConflict {
		t.Fatalf("double approve %d", st)
	}

	// Tampered plan: hash no longer matches.
	var p2 planResp
	if st := e.do("POST", "/api/prompts/plan", map[string]any{"prompt": "again"}, &p2); st != http.StatusCreated {
		t.Fatalf("second plan %d", st)
	}
	e.exec(`UPDATE crawl_runs SET plan = jsonb_set(plan, '{limits,max_items}', '199') WHERE id = $1`, p2.Run.ID)
	if st := e.do("POST", "/api/prompts/"+itoa(p2.Run.ID)+"/approve", nil, nil); st != http.StatusConflict {
		t.Fatalf("tampered approve %d", st)
	}
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM crawl_jobs WHERE run_id = $1`, p2.Run.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("tampered run got %d jobs", n)
	}
	manual := e.id(`INSERT INTO crawl_runs (trigger, status) VALUES ('manual', 'queued') RETURNING id`)
	if st := e.do("POST", "/api/prompts/"+itoa(manual)+"/approve", nil, nil); st != http.StatusConflict {
		t.Fatalf("manual approve %d", st)
	}
	if st := e.do("POST", "/api/prompts/999999/approve", nil, nil); st != http.StatusNotFound {
		t.Fatalf("missing approve %d", st)
	}
}

func TestPlanFailures(t *testing.T) {
	// No completer: 503 and no run row.
	e := newEnv(t, true)
	var p planResp
	if st := e.do("POST", "/api/prompts/plan", map[string]any{"prompt": "biryani"}, &p); st != http.StatusServiceUnavailable || p.Error == "" {
		t.Fatalf("no completer %d %+v", st, p)
	}
	var runs int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM crawl_runs`).Scan(&runs)
	if runs != 0 {
		t.Fatalf("runs %d", runs)
	}
	if st := e.do("POST", "/api/prompts/plan", map[string]any{"prompt": "  "}, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("empty prompt %d", st)
	}

	// Invalid plan: unknown region -> 422, run failed with stats.
	bad := &fakeCompleter{out: `{"platforms":["reddit"],"region":{"level":"city","name":"Atlantis"},"queries":[],"subreddits":["bangalore"],
		"youtube_channels":[],"ig_accounts":[],"hashtags":[],"date_from":null,"limits":{"max_pages":1,"max_items":10}}`}
	e2 := newEnv(t, true, withCompleters(bad))
	if st := e2.do("POST", "/api/prompts/plan", map[string]any{"prompt": "food in Atlantis"}, &p); st != http.StatusUnprocessableEntity || len(p.Details) != 1 || p.RunID == 0 {
		t.Fatalf("invalid plan %d %+v", st, p)
	}
	var status, stage string
	if err := e2.pool.QueryRow(e2.ctx, `SELECT status, stats->>'stage' FROM crawl_runs WHERE id = $1`, p.RunID).Scan(&status, &stage); err != nil ||
		status != "failed" || stage != "validation" {
		t.Fatalf("failed run %s %s %v", status, stage, err)
	}

	// Every completer out of budget or unconfigured: 503, run failed.
	e3 := newEnv(t, true, withCompleters(&fakeCompleter{err: llm.ErrBudgetExhausted}, &fakeCompleter{err: llm.ErrNotConfigured}))
	if st := e3.do("POST", "/api/prompts/plan", map[string]any{"prompt": "biryani"}, &p); st != http.StatusServiceUnavailable || p.RunID == 0 {
		t.Fatalf("budget %d %+v", st, p)
	}
	// Other LLM errors: 502.
	e4 := newEnv(t, true, withCompleters(&fakeCompleter{err: llm.ErrInvalidOutput}))
	if st := e4.do("POST", "/api/prompts/plan", map[string]any{"prompt": "biryani"}, &p); st != http.StatusBadGateway {
		t.Fatalf("invalid output %d %+v", st, p)
	}
}
