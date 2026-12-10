package api

import (
	"net/http"
	"testing"
	"time"
)

func TestTargetsCRUD(t *testing.T) {
	e := newEnv(t, false)
	var created struct {
		Target struct {
			ID      int64  `json:"id"`
			Value   string `json:"value"`
			Enabled bool   `json:"enabled"`
		} `json:"target"`
		Created bool `json:"created"`
	}
	if st := e.do("POST", "/api/targets", map[string]any{"platform": "reddit", "kind": "subreddit", "value": "r/Bangalore"}, &created); st != http.StatusCreated {
		t.Fatalf("create status %d", st)
	}
	if created.Target.Value != "bangalore" || !created.Created || !created.Target.Enabled {
		t.Fatalf("created %+v", created)
	}
	if st := e.do("POST", "/api/targets", map[string]any{"platform": "reddit", "kind": "subreddit", "value": "bangalore"}, &created); st != http.StatusOK || created.Created {
		t.Fatalf("duplicate create status %d %+v", st, created)
	}
	var verr struct {
		Error   string       `json:"error"`
		Details []FieldError `json:"details"`
	}
	if st := e.do("POST", "/api/targets", map[string]any{"platform": "reddit", "kind": "channel", "value": "", "budget_pages": 0}, &verr); st != http.StatusUnprocessableEntity || len(verr.Details) != 3 {
		t.Fatalf("validation status %d %+v", st, verr)
	}
	if st := e.do("POST", "/api/targets", `{"platform":"reddit","bogus":1}`, nil); st != http.StatusBadRequest {
		t.Fatalf("unknown field status %d", st)
	}
	var patched struct {
		Target struct {
			Enabled     bool `json:"enabled"`
			BudgetPages int  `json:"budget_pages"`
		} `json:"target"`
	}
	id := created.Target.ID
	if st := e.do("PATCH", "/api/targets/"+itoa(id), map[string]any{"enabled": false, "budget_pages": 2}, &patched); st != http.StatusOK || patched.Target.Enabled || patched.Target.BudgetPages != 2 {
		t.Fatalf("patch status %d %+v", st, patched)
	}
	if st := e.do("PATCH", "/api/targets/999999", map[string]any{"enabled": true}, nil); st != http.StatusNotFound {
		t.Fatalf("patch missing status %d", st)
	}
	if st := e.do("PATCH", "/api/targets/"+itoa(id), map[string]any{"region_id": 424242}, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("patch bad region status %d", st)
	}
	var list struct {
		Targets []map[string]any `json:"targets"`
	}
	if st := e.do("GET", "/api/targets?platform=reddit", nil, &list); st != http.StatusOK || len(list.Targets) != 1 {
		t.Fatalf("list status %d %+v", st, list)
	}
}

func TestRunNowAndRuns(t *testing.T) {
	e := newEnv(t, false)
	e.exec(`INSERT INTO targets (platform, kind, value) VALUES ('reddit','subreddit','bangalore'), ('youtube','channel','UCaaaaaaaaaaaaaaaaaaaaaa')`)
	var verr struct {
		Details []FieldError `json:"details"`
	}
	if st := e.do("POST", "/api/runs", map[string]any{"platforms": []string{"twitter"}}, &verr); st != http.StatusUnprocessableEntity || len(verr.Details) != 1 {
		t.Fatalf("bad platform status %d %+v", st, verr)
	}
	var res struct {
		Run struct {
			ID      int64  `json:"id"`
			Trigger string `json:"trigger"`
			Status  string `json:"status"`
		} `json:"run"`
		Enqueued   int            `json:"enqueued"`
		Duplicates int            `json:"duplicates"`
		Clamped    map[string]int `json:"clamped"`
	}
	if st := e.do("POST", "/api/runs", map[string]any{"platforms": []string{"reddit"}, "max_pages": 50}, &res); st != http.StatusAccepted {
		t.Fatalf("run now status %d", st)
	}
	if res.Enqueued != 1 || res.Run.Trigger != "manual" || res.Run.Status != "running" || res.Clamped["max_pages"] != 3 {
		t.Fatalf("run now %+v", res)
	}
	var maxPages int
	if err := e.pool.QueryRow(e.ctx, `SELECT (args->>'max_pages')::int FROM river_job WHERE kind='fetch_target'`).Scan(&maxPages); err != nil || maxPages != 3 {
		t.Fatalf("river max_pages %d err %v", maxPages, err)
	}
	// Empty body: every enabled target; the reddit one is a duplicate this hour.
	if st := e.do("POST", "/api/runs", nil, &res); st != http.StatusAccepted || res.Enqueued != 1 || res.Duplicates != 1 {
		t.Fatalf("run now (all) status %d %+v", st, res)
	}
	var runs struct {
		Runs []struct {
			ID int64 `json:"id"`
		} `json:"runs"`
	}
	if st := e.do("GET", "/api/runs", nil, &runs); st != http.StatusOK || len(runs.Runs) != 2 {
		t.Fatalf("list runs %d %+v", st, runs)
	}
	var one struct {
		Run       map[string]any `json:"run"`
		Purpose   string         `json:"purpose"`
		JobCounts map[string]int `json:"job_counts"`
	}
	if st := e.do("GET", "/api/runs/"+itoa(res.Run.ID), nil, &one); st != http.StatusOK || one.Purpose != "full" || one.JobCounts["skipped"] != 1 {
		t.Fatalf("get run %d %+v", st, one)
	}
	var jobsResp struct {
		Jobs []map[string]any `json:"jobs"`
	}
	if st := e.do("GET", "/api/runs/"+itoa(res.Run.ID)+"/jobs", nil, &jobsResp); st != http.StatusOK || len(jobsResp.Jobs) != 2 {
		t.Fatalf("run jobs %d %+v", st, jobsResp)
	}
	if st := e.do("GET", "/api/runs/99999", nil, nil); st != http.StatusNotFound {
		t.Fatalf("missing run %d", st)
	}
	if st := e.do("GET", "/api/runs/abc/jobs", nil, nil); st != http.StatusBadRequest {
		t.Fatalf("bad id %d", st)
	}
}

func TestRegionsQuotasBudget(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) // 15:30 IST
	e := newEnv(t, true, func(s *Server) {
		s.Now = func() time.Time { return now }
		s.Cfg.Env.LLMDailyCapUSD = 0.5
	})
	var regions struct {
		Regions []struct {
			Name     string           `json:"name"`
			Children []map[string]any `json:"children"`
		} `json:"regions"`
	}
	if st := e.do("GET", "/api/regions", nil, &regions); st != http.StatusOK || len(regions.Regions) != 1 || regions.Regions[0].Name != "India" || len(regions.Regions[0].Children) == 0 {
		t.Fatalf("regions %d %+v", st, regions)
	}
	var q map[string]any
	if st := e.do("GET", "/api/quotas", nil, &q); st != http.StatusOK || q["day"] != "2026-12-09" {
		t.Fatalf("quotas %d %+v", st, q)
	}
	yt := q["youtube"].(map[string]any)
	if yt["search_calls_cap"].(float64) != 100 {
		t.Fatalf("youtube quota %+v", yt)
	}
	e.exec(`INSERT INTO llm_budget_day (day, cap_usd, reserved_usd, spent_usd) VALUES ('2026-12-07', 1, 0, 0.25)`)
	var b struct {
		Day      string  `json:"day"`
		CapUSD   float64 `json:"cap_usd"`
		SpentUSD float64 `json:"spent_usd"`
		Days     []struct {
			Day      string  `json:"day"`
			SpentUSD float64 `json:"spent_usd"`
			CapUSD   float64 `json:"cap_usd"`
		} `json:"last_7_days"`
	}
	if st := e.do("GET", "/api/budget", nil, &b); st != http.StatusOK {
		t.Fatalf("budget %d", st)
	}
	if b.Day != "2026-12-09" || b.CapUSD != 0.5 || len(b.Days) != 7 || b.Days[0].Day != "2026-12-03" || b.Days[4].SpentUSD != 0.25 || b.Days[4].CapUSD != 1 {
		t.Fatalf("budget %+v", b)
	}
}

func TestCORSPreflight(t *testing.T) {
	e := newEnv(t, false)
	req, _ := http.NewRequest(http.MethodOptions, e.ts.URL+"/api/targets", nil)
	req.Header.Set("Origin", AllowedOrigin)
	req.Header.Set("Access-Control-Request-Method", "PATCH")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != AllowedOrigin ||
		resp.Header.Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("preflight %d %v", resp.StatusCode, resp.Header)
	}
	req, _ = http.NewRequest(http.MethodOptions, e.ts.URL+"/api/targets", nil)
	req.Header.Set("Origin", "http://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign origin allowed: %v", resp.Header)
	}
}
