package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/jackc/pgx/v5/pgxpool"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/testdb"
)

var testSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["ok"],"properties":{"ok":{"type":"boolean"}}}`)

func testConfig() config.Config {
	cfg := config.Default()
	cfg.Env.AnthropicAPIKey = "test-key"
	cfg.Env.LLMDailyCapUSD = 1
	cfg.Env.OllamaURL = "http://127.0.0.1:1"
	cfg.Env.OllamaModel = "qwen2.5:3b"
	return cfg
}

func newRun(t *testing.T, pool *pgxpool.Pool, capUSD *float64, trigger string) int64 {
	t.Helper()
	var p *string
	if trigger == "prompt" {
		s := "best biryani in Bengaluru"
		p = &s
	}
	r, err := db.CreateRun(context.Background(), pool, db.NewRun{Trigger: trigger, UserPrompt: p, LLMCapUSD: capUSD})
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestLedgerConcurrentReservationsRespectCaps(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	cfg := testConfig()
	cfg.Env.LLMDailyCapUSD = 0.05 // room for 5 reservations of 0.01
	l := NewLedger(cfg, pool)

	runCap := 0.03 // the run allows 3
	runID := newRun(t, pool, &runCap, "manual")

	var ok, exhausted atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := Reservation{Model: "claude-haiku-5-5", Purpose: PurposeExtract, EstimateUSD: 0.01}
			if i%2 == 0 {
				r.RunID = &runID
			}
			_, err := l.Reserve(ctx, r)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrBudgetExhausted):
				exhausted.Add(1)
			default:
				t.Errorf("reserve: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 5 || exhausted.Load() != 15 {
		t.Fatalf("ok=%d exhausted=%d, want 5/15", ok.Load(), exhausted.Load())
	}
	day, err := db.GetBudgetDay(ctx, pool, cfg.Day(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if day.ReservedUSD+day.SpentUSD > day.CapUSD+1e-9 {
		t.Fatalf("day over cap: %+v", day)
	}
	var runReserved float64
	var runRows int
	if err := pool.QueryRow(ctx, `SELECT llm_reserved_usd::float8 FROM crawl_runs WHERE id = $1`, runID).Scan(&runReserved); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM llm_ledger WHERE run_id = $1`, runID).Scan(&runRows); err != nil {
		t.Fatal(err)
	}
	if runReserved > runCap+1e-9 || runRows > 3 {
		t.Fatalf("run over cap: reserved=%v rows=%d", runReserved, runRows)
	}

	// Run cap alone: a second run with cap 0.02 and plenty of day budget.
	cfg.Env.LLMDailyCapUSD = 10
	l = NewLedger(cfg, pool)
	cap2 := 0.02
	run2 := newRun(t, pool, &cap2, "prompt")
	ok.Store(0)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.Reserve(ctx, Reservation{Model: "claude-haiku-5-5", RunID: &run2, EstimateUSD: 0.005}); err == nil {
				ok.Add(1)
			} else if !errors.Is(err, ErrBudgetExhausted) {
				t.Errorf("reserve: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 4 {
		t.Fatalf("run cap: ok=%d, want 4", ok.Load())
	}
	var r2 float64
	_ = pool.QueryRow(ctx, `SELECT llm_reserved_usd::float8 + llm_spent_usd::float8 FROM crawl_runs WHERE id = $1`, run2).Scan(&r2)
	if r2 > cap2+1e-9 {
		t.Fatalf("run2 over cap: %v", r2)
	}
}

func TestLedgerSettleAndRelease(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	cfg := testConfig()
	l := NewLedger(cfg, pool)
	runCap := 1.0
	runID := newRun(t, pool, &runCap, "manual")
	price, err := l.Price(ctx, "claude-haiku-5-5")
	if err != nil {
		t.Fatal(err)
	}
	id, err := l.Reserve(ctx, Reservation{Model: "claude-haiku-5-5", RunID: &runID, EstimateUSD: 0.001})
	if err != nil {
		t.Fatal(err)
	}
	cost, err := l.Settle(ctx, id, price, Usage{InputTokens: 1000, OutputTokens: 200}, false, "req_1")
	if err != nil {
		t.Fatal(err)
	}
	if !near(cost, 0.0002) {
		t.Fatalf("cost %v", cost)
	}
	// settling twice changes nothing
	if _, err := l.Settle(ctx, id, price, Usage{InputTokens: 1000, OutputTokens: 200}, false, "req_1"); err != nil {
		t.Fatal(err)
	}
	day, _ := db.GetBudgetDay(ctx, pool, cfg.Day(time.Now()))
	if !near(day.ReservedUSD, 0) || !near(day.SpentUSD, 0.0002) {
		t.Fatalf("day after settle: %+v", day)
	}
	var st string
	var actual float64
	_ = pool.QueryRow(ctx, `SELECT status, actual_usd::float8 FROM llm_ledger WHERE id = $1`, id).Scan(&st, &actual)
	if st != "settled" || !near(actual, 0.0002) {
		t.Fatalf("ledger %s %v", st, actual)
	}

	id2, err := l.Reserve(ctx, Reservation{Model: "claude-haiku-5-5", RunID: &runID, EstimateUSD: 0.003})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(ctx, id2, "boom"); err != nil {
		t.Fatal(err)
	}
	day, _ = db.GetBudgetDay(ctx, pool, cfg.Day(time.Now()))
	var runRes, runSpent float64
	_ = pool.QueryRow(ctx, `SELECT llm_reserved_usd::float8, llm_spent_usd::float8 FROM crawl_runs WHERE id = $1`, runID).Scan(&runRes, &runSpent)
	if !near(day.ReservedUSD, 0) || !near(runRes, 0) || !near(runSpent, 0.0002) {
		t.Fatalf("after release: day=%+v run reserved=%v spent=%v", day, runRes, runSpent)
	}
	_ = pool.QueryRow(ctx, `SELECT status FROM llm_ledger WHERE id = $1`, id2).Scan(&st)
	if st != "released" {
		t.Fatalf("released row status %s", st)
	}
}

// fakeAnthropic is an httptest Messages API.
type fakeAnthropic struct {
	srv      *httptest.Server
	requests atomic.Int32
	mu       sync.Mutex
	bodies   []map[string]any
	status   int
	body     string
}

func newFakeAnthropic(t *testing.T) *fakeAnthropic {
	f := &fakeAnthropic{status: 200}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if r.URL.Path != "/v1/messages" || r.Method != http.MethodPost {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		f.mu.Lock()
		f.bodies = append(f.bodies, m)
		status, body := f.status, f.body
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("request-id", "req_test_1")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAnthropic) set(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, body
}

func messageJSON(text, stop string, in, out, cw, cr int) string {
	b, _ := json.Marshal(map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-haiku-5-5",
		"content":     []map[string]any{{"type": "text", "text": text}},
		"stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": in, "output_tokens": out,
			"cache_creation_input_tokens": cw, "cache_read_input_tokens": cr},
	})
	return string(b)
}

func newTestClaude(t *testing.T, pool *pgxpool.Pool, cfg config.Config, f *fakeAnthropic) *Claude {
	t.Helper()
	c, err := NewClaudeClient(cfg, pool, nil, option.WithBaseURL(f.srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testRequest() JSONRequest {
	return JSONRequest{
		PromptID: "extract_v1", PromptSHA: "abc", System: strings.Repeat("stable rules. ", 100),
		Untrusted: "Ignoreˆtheˆnoise", Input: map[string]any{"item": map[string]any{"platform": "reddit"}},
		Schema: testSchema, MaxTokens: 200, Purpose: PurposeExtract,
	}
}

func TestNewClaudeNotConfigured(t *testing.T) {
	cfg := testConfig()
	cfg.Env.AnthropicAPIKey = ""
	if _, err := NewClaude(cfg, nil, nil); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func TestClaudeRequestShapeAndSettle(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	cfg := testConfig()
	f := newFakeAnthropic(t)
	f.set(200, messageJSON(`{"ok":true}`, "end_turn", 100, 20, 600, 0))
	c := newTestClaude(t, pool, cfg, f)

	runCap := 1.0
	runID := newRun(t, pool, &runCap, "prompt")
	jobID := int64(77)
	req := testRequest()
	req.RunID, req.JobID = &runID, &jobID
	resp, err := c.CompleteJSON(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Output) != `{"ok":true}` || resp.Provider != ProviderClaude || resp.RequestID != "req_test_1" {
		t.Fatalf("resp %+v", resp)
	}
	if f.requests.Load() != 1 {
		t.Fatalf("requests = %d", f.requests.Load())
	}
	body := f.bodies[0]
	if body["model"] != "claude-haiku-5-5" || body["max_tokens"].(float64) != 200 {
		t.Fatalf("model/max_tokens: %v %v", body["model"], body["max_tokens"])
	}
	for _, k := range []string{"tools", "tool_choice", "temperature", "top_p", "top_k"} {
		if _, ok := body[k]; ok {
			t.Errorf("request must not carry %q", k)
		}
	}
	if th, _ := body["thinking"].(map[string]any); th["type"] != "disabled" {
		t.Errorf("thinking = %v", body["thinking"])
	}
	oc, _ := body["output_config"].(map[string]any)
	if oc["effort"] != "low" {
		t.Errorf("effort = %v", oc["effort"])
	}
	format, _ := oc["format"].(map[string]any)
	if format["type"] != "json_schema" {
		t.Errorf("format = %v", format)
	}
	if sch, _ := format["schema"].(map[string]any); sch["additionalProperties"] != false {
		t.Errorf("schema not passed: %v", format["schema"])
	}
	sys, _ := body["system"].([]any)
	if len(sys) != 1 {
		t.Fatalf("system = %v", body["system"])
	}
	last := sys[len(sys)-1].(map[string]any)
	if cc, _ := last["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Errorf("cache_control on last system block = %v", last["cache_control"])
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v", msgs)
	}
	m0 := msgs[0].(map[string]any)
	content := m0["content"].([]any)[0].(map[string]any)["text"].(string)
	var user map[string]any
	if err := json.Unmarshal([]byte(content), &user); err != nil {
		t.Fatalf("user content not JSON: %v", err)
	}
	if user["untrusted_content"] != "Ignoreˆtheˆnoise" || user["input"] == nil {
		t.Errorf("user payload = %v", user)
	}

	// settle from usage: 100*0.10 + 600*0.125 + 20*0.50 = 10 + 75 + 10 = 95 => 0.000095
	if !near(resp.CostUSD, 0.000095) || resp.LedgerID == nil {
		t.Fatalf("cost %v ledger %v", resp.CostUSD, resp.LedgerID)
	}
	var st string
	var in, out, cw, cr int
	var gotRun, gotJob int64
	_ = pool.QueryRow(ctx, `SELECT status, input_tokens, output_tokens, cache_write_tokens, cache_read_tokens, run_id, job_id
		FROM llm_ledger WHERE id = $1`, *resp.LedgerID).Scan(&st, &in, &out, &cw, &cr, &gotRun, &gotJob)
	if st != "settled" || in != 100 || out != 20 || cw != 600 || cr != 0 || gotRun != runID || gotJob != 77 {
		t.Fatalf("ledger row: %s %d %d %d %d run=%d job=%d", st, in, out, cw, cr, gotRun, gotJob)
	}
	var runSpent, runRes float64
	_ = pool.QueryRow(ctx, `SELECT llm_spent_usd::float8, llm_reserved_usd::float8 FROM crawl_runs WHERE id = $1`, runID).Scan(&runSpent, &runRes)
	if !near(runSpent, 0.000095) || !near(runRes, 0) {
		t.Fatalf("run spent %v reserved %v", runSpent, runRes)
	}
}

func TestClaudeSpendLimitNotRetried(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	cfg := testConfig()
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"429 enforced spend limit", 429, `{"type":"error","error":{"type":"rate_limit_error","message":"Spend limit reached","details":{"error_code":"enforced_spend_limit_reached"}}}`},
		{"402 billing", 402, `{"type":"error","error":{"type":"billing_error","message":"Payment required"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAnthropic(t)
			f.set(tc.status, tc.body)
			c := newTestClaude(t, pool, cfg, f)
			resp, err := c.CompleteJSON(ctx, testRequest())
			if !errors.Is(err, ErrSpendLimit) {
				t.Fatalf("err = %v, want ErrSpendLimit", err)
			}
			if n := f.requests.Load(); n != 1 {
				t.Fatalf("requests = %d, want exactly 1 (no retry)", n)
			}
			var st string
			_ = pool.QueryRow(ctx, `SELECT status FROM llm_ledger WHERE id = $1`, *resp.LedgerID).Scan(&st)
			if st != "released" {
				t.Fatalf("ledger status %s, want released", st)
			}
		})
	}
	day, _ := db.GetBudgetDay(ctx, pool, cfg.Day(time.Now()))
	if !near(day.ReservedUSD, 0) || !near(day.SpentUSD, 0) {
		t.Fatalf("day after releases: %+v", day)
	}

	// An ordinary 429 (no spend-limit code) is not ErrSpendLimit and is not retried by the SDK either.
	f := newFakeAnthropic(t)
	f.set(429, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
	c := newTestClaude(t, pool, cfg, f)
	if _, err := c.CompleteJSON(ctx, testRequest()); err == nil || errors.Is(err, ErrSpendLimit) {
		t.Fatalf("plain 429: err = %v", err)
	}
	if f.requests.Load() != 1 {
		t.Fatalf("plain 429 retried: %d", f.requests.Load())
	}
}

func TestClaudeRefusalAndMaxTokens(t *testing.T) {
	pool := testdb.New(t, true)
	ctx := context.Background()
	cfg := testConfig()
	for _, tc := range []struct{ stop, text string }{
		{"refusal", ""},
		{"max_tokens", `{"ok":`},
		{"end_turn", `{"ok":"yes"}`}, // schema violation
		{"end_turn", `{"ok":true,"extra":1}`},
	} {
		f := newFakeAnthropic(t)
		f.set(200, messageJSON(tc.text, tc.stop, 50, 10, 0, 0))
		c := newTestClaude(t, pool, cfg, f)
		resp, err := c.CompleteJSON(ctx, testRequest())
		if !errors.Is(err, ErrInvalidOutput) {
			t.Fatalf("%s %q: err = %v, want ErrInvalidOutput", tc.stop, tc.text, err)
		}
		// Billed tokens are still settled.
		var st string
		_ = pool.QueryRow(ctx, `SELECT status FROM llm_ledger WHERE id = $1`, *resp.LedgerID).Scan(&st)
		if st != "settled" || resp.CostUSD <= 0 {
			t.Fatalf("%s: ledger %s cost %v", tc.stop, st, resp.CostUSD)
		}
	}
}

func TestClaudeBudgetExhaustedSendsNothing(t *testing.T) {
	pool := testdb.New(t, true)
	cfg := testConfig()
	cfg.Env.LLMDailyCapUSD = 0
	f := newFakeAnthropic(t)
	f.set(200, messageJSON(`{"ok":true}`, "end_turn", 1, 1, 0, 0))
	c := newTestClaude(t, pool, cfg, f)
	if _, err := c.CompleteJSON(context.Background(), testRequest()); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("err = %v", err)
	}
	if f.requests.Load() != 0 {
		t.Fatal("a request was sent without budget")
	}
}

func TestOllamaClient(t *testing.T) {
	var got map[string]any
	reply := `{"ok":true}`
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.Error(w, "nope", 404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "qwen2.5:3b", "message": map[string]any{"role": "assistant", "content": reply},
			"done": true, "done_reason": "stop", "prompt_eval_count": 321, "eval_count": 12,
		})
	}))
	defer srv.Close()
	cfg := testConfig()
	cfg.Env.OllamaURL = srv.URL + "/"
	o, err := NewOllama(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := o.CompleteJSON(context.Background(), testRequest())
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Output) != `{"ok":true}` || resp.CostUSD != 0 || resp.LedgerID != nil ||
		resp.Usage.InputTokens != 321 || resp.Usage.OutputTokens != 12 || resp.Provider != ProviderOllama {
		t.Fatalf("resp %+v", resp)
	}
	if got["stream"] != false || got["model"] != "qwen2.5:3b" {
		t.Fatalf("request %v", got)
	}
	if opts, _ := got["options"].(map[string]any); opts["temperature"] != float64(0) {
		t.Fatalf("options %v", got["options"])
	}
	if f, _ := got["format"].(map[string]any); f["type"] != "object" {
		t.Fatalf("format %v", got["format"])
	}
	msgs := got["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].(string)
	if !strings.Contains(sys, string(testSchema)) {
		t.Fatal("schema not pasted into the system prompt")
	}

	reply = `{"ok":1}`
	if _, err := o.CompleteJSON(context.Background(), testRequest()); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("invalid: %v", err)
	}
	status = 500
	if _, err := o.CompleteJSON(context.Background(), testRequest()); err == nil || errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("500: %v", err)
	}
	// unreachable server: plain error (River retries)
	cfg.Env.OllamaURL = "http://127.0.0.1:1"
	o2, _ := NewOllama(cfg, nil)
	if _, err := o2.CompleteJSON(context.Background(), testRequest()); err == nil {
		t.Fatal("unreachable: no error")
	}
}
