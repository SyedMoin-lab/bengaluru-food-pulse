package api

import (
	"net/http"
	"testing"
	"time"
)

func TestRunNowAndRuns(t *testing.T) {
	e := newEnv(t, false)
	e.exec(`INSERT INTO targets (platform, kind, value) VALUES ('reddit','subreddit','bangalore'), ('instagram','ig_account','meghana.foods')`)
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
		Enqueued   int `json:"enqueued"`
		Duplicates int `json:"duplicates"`
	}
	if st := e.do("POST", "/api/runs", map[string]any{"platforms": []string{"reddit"}}, &res); st != http.StatusAccepted {
		t.Fatalf("run now status %d", st)
	}
	if res.Enqueued != 1 || res.Run.Trigger != "manual" || res.Run.Status != "running" {
		t.Fatalf("run now %+v", res)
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
		JobCounts map[string]int `json:"job_counts"`
	}
	if st := e.do("GET", "/api/runs/"+itoa(res.Run.ID), nil, &one); st != http.StatusOK || one.JobCounts["skipped"] != 1 {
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

func TestQuotasBudget(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) // 15:30 IST
	e := newEnv(t, true, func(s *Server) {
		s.Now = func() time.Time { return now }
		s.Cfg.Env.LLMDailyCapUSD = 0.5
	})
	var q map[string]any
	if st := e.do("GET", "/api/quotas", nil, &q); st != http.StatusOK || q["day"] != "2026-12-09" {
		t.Fatalf("quotas %d %+v", st, q)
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
