package jobs

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/jackc/pgx/v5/pgxpool"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/llm"
)

// fakeBatchAPI serves create / get / results for one batch.
type fakeBatchAPI struct {
	mu        sync.Mutex
	srv       *httptest.Server
	created   []map[string]any // request entries of the create call
	creates   int
	gets      int
	ended     bool
	resultFor func(i int, customID string) string // result JSON (the "result" object)
}

func batchJSON(id, status string, ended bool) string {
	ts := time.Now().UTC().Format(time.RFC3339)
	endedAt := "null"
	if ended {
		endedAt = `"` + ts + `"`
	}
	return fmt.Sprintf(`{"id":%q,"type":"message_batch","processing_status":%q,"request_counts":{"processing":0,"succeeded":1,"errored":1,"canceled":0,"expired":1},"created_at":%q,"expires_at":%q,"ended_at":%s,"archived_at":null,"cancel_initiated_at":null,"results_url":null}`,
		id, status, ts, ts, endedAt)
}

func newFakeBatchAPI(t *testing.T) *fakeBatchAPI {
	f := &fakeBatchAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/messages/batches":
			f.creates++
			var body struct {
				Requests []map[string]any `json:"requests"`
			}
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			f.created = body.Requests
			_, _ = io.WriteString(w, batchJSON("msgbatch_test", "in_progress", false))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/messages/batches/msgbatch_test":
			f.gets++
			status := "in_progress"
			if f.ended {
				status = "ended"
			}
			_, _ = io.WriteString(w, batchJSON("msgbatch_test", status, f.ended))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/messages/batches/msgbatch_test/results":
			w.Header().Set("Content-Type", "application/x-jsonl")
			// Results in reverse (not request) order.
			for i := len(f.created) - 1; i >= 0; i-- {
				id, _ := f.created[i]["custom_id"].(string)
				fmt.Fprintf(w, "{\"custom_id\":%q,\"result\":%s}\n", id, f.resultFor(i, id))
			}
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func succeededResult(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "succeeded", "message": map[string]any{
		"id": "msg_b1", "type": "message", "role": "assistant", "model": "claude-haiku-5-5",
		"content":     []map[string]any{{"type": "text", "text": text}},
		"stop_reason": "end_turn", "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 1000, "output_tokens": 100, "cache_creation_input_tokens": 0,
			"cache_read_input_tokens": 0},
	}})
	return string(b)
}

func TestEnrichBatchSubmitPollApplyAndSweep(t *testing.T) {
	e := newE2E(t)
	e.restaurant("Meghana Foods", "Koramangala")
	cfg := e.deps.Cfg
	cfg.Env.AnthropicAPIKey = "test-key"
	cfg.Env.LLMDailyCapUSD = 1
	cfg.LLM.BatchMinItems = 3
	e.deps.Cfg = cfg
	p := newProcessor(e.deps)
	p.inserter = &recInserter{}
	var ids []int64
	for i := range 3 {
		it := e.post(fmt.Sprintf("t3_bat%d", i), "bangalore", enrichTitle, enrichBody+fmt.Sprintf(" Visit %d.", i))
		e.process(p, it.ID, 1, false)
		ids = append(ids, it.ID)
	}

	f := newFakeBatchAPI(t)
	f.resultFor = func(i int, _ string) string {
		switch i {
		case 0:
			return succeededResult(ollamaReply(0.9))
		case 1:
			return `{"type":"errored","error":{"type":"error","error":{"type":"invalid_request_error","message":"bad request"},"request_id":"req_x"}}`
		default:
			return `{"type":"expired"}`
		}
	}
	claude, err := llm.NewClaudeClient(cfg, e.pool, nil, option.WithBaseURL(f.srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	en, rec := newTestEnricher(e, nil, claude)
	for _, id := range ids {
		res, err := en.work(e.ctx, EnrichLLMArgs{ItemID: id, Version: 1, Tier: TierClaude, RunID: e.runID}, 500+id, rec)
		if err != nil || res.Outcome != EnrichBatched {
			t.Fatalf("queue: %v %s", err, res.Outcome)
		}
	}
	b := newBatcher(en)

	// Tick 1: submit.
	r1, err := b.tick(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Locked || r1.Submitted != "msgbatch_test" || r1.Requests != 3 || f.creates != 1 {
		t.Fatalf("tick1 %+v creates=%d", r1, f.creates)
	}
	if len(f.created) != 3 {
		t.Fatalf("created %d", len(f.created))
	}
	params := f.created[0]["params"].(map[string]any)
	if th := params["thinking"].(map[string]any); th["type"] != "disabled" {
		t.Errorf("batch thinking %v", params["thinking"])
	}
	if oc := params["output_config"].(map[string]any); oc["effort"] != "low" || oc["format"].(map[string]any)["type"] != "json_schema" {
		t.Errorf("batch output_config %v", params["output_config"])
	}
	for _, k := range []string{"tools", "temperature"} {
		if _, ok := params[k]; ok {
			t.Errorf("batch params carry %s", k)
		}
	}
	if n := e.count(`SELECT count(*) FROM llm_ledger WHERE status = 'reserved' AND batch_id = 'msgbatch_test' AND batch_custom_id IS NOT NULL`); n != 3 {
		t.Fatalf("reserved batch ledger rows %d", n)
	}
	if n := e.count(`SELECT count(*) FROM llm_batch_pending WHERE batch_id = 'msgbatch_test'`); n != 3 {
		t.Fatalf("pending linked %d", n)
	}

	// Sweeper: an old non-batch reservation expires; in-flight batch
	// reservations (even past the TTL) stay.
	stale, err := claude.Ledger().Reserve(e.ctx, llm.Reservation{Model: "claude-haiku-5-5", EstimateUSD: 0.001})
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE llm_ledger SET created_at = now() - interval '2 hours' WHERE id = $1 OR batch_id = 'msgbatch_test'`, stale)
	n, err := sweepReservations(e.ctx, en)
	if err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	var st string
	_ = e.pool.QueryRow(e.ctx, `SELECT status FROM llm_ledger WHERE id = $1`, stale).Scan(&st)
	if st != "expired" {
		t.Fatalf("stale status %s", st)
	}
	if n := e.count(`SELECT count(*) FROM llm_ledger WHERE status = 'reserved' AND batch_id = 'msgbatch_test'`); n != 3 {
		t.Fatalf("sweeper touched in-flight batch reservations: %d left", n)
	}

	// Tick 2: still in progress -> nothing applied, nothing resubmitted.
	r2, err := b.tick(e.ctx)
	if err != nil || r2.Applied != 0 || r2.Submitted != "" || f.creates != 1 {
		t.Fatalf("tick2 %+v %v", r2, err)
	}

	// Tick 3: ended -> results in reverse order.
	f.mu.Lock()
	f.ended = true
	f.mu.Unlock()
	r3, err := b.tick(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r3.Applied != 1 || r3.Released != 2 || r3.Requeued != 2 {
		t.Fatalf("tick3 %+v", r3)
	}
	first := ids[0]
	var cost float64
	var lst string
	if err := e.pool.QueryRow(e.ctx, `SELECT l.status, l.actual_usd::float8 FROM extractions x JOIN llm_ledger l ON l.id = x.ledger_id
		WHERE x.item_id = $1 AND x.method = 'claude'`, first).Scan(&lst, &cost); err != nil {
		t.Fatal(err)
	}
	// (1000*0.10 + 100*0.50) * 0.5 = 75 per 1e6
	if lst != "settled" || cost < 0.0000749 || cost > 0.0000751 {
		t.Fatalf("settled %s %v", lst, cost)
	}
	if n := e.count(`SELECT count(*) FROM llm_ledger WHERE batch_id = 'msgbatch_test' AND status = 'released'`); n != 2 {
		t.Fatalf("released %d", n)
	}
	if n := e.count(`SELECT count(*) FROM llm_batch_pending WHERE batch_id IS NULL AND attempts = 1`); n != 2 {
		t.Fatalf("requeued %d", n)
	}
	if n := e.count(`SELECT count(*) FROM llm_batches WHERE id = 'msgbatch_test' AND status = 'applied'`); n != 1 {
		t.Fatal("batch not marked applied")
	}
	day, _ := db.GetBudgetDay(e.ctx, e.pool, cfg.Day(time.Now()))
	if day.ReservedUSD > 1e-9 {
		t.Fatalf("day reserved left %v", day.ReservedUSD)
	}
	if !strings.Contains(e.logs.String(), "batch result applied") {
		t.Error("missing apply log")
	}
}

func TestEnrichBackfill(t *testing.T) {
	e := newE2E(t)
	p := newProcessor(e.deps)
	p.inserter = &recInserter{}
	ask := e.post("t3_bf1", "bangalore", askTitle, askBody)
	e.process(p, ask.ID, 1, false)
	oll := &fakeCompleter{provider: llm.ProviderOllama, model: "m", out: `{"conf":0.9,"r":[]}`}
	en, rec := newTestEnricher(e, oll, nil)
	n, err := backfill(e.ctx, en, rec)
	if err != nil || n != 1 {
		t.Fatalf("backfill %d %v", n, err)
	}
	if _, err := en.work(e.ctx, EnrichLLMArgs{ItemID: ask.ID, Version: 1, Tier: TierOllama}, 1, rec); err != nil {
		t.Fatal(err)
	}
	rec2 := &recInserter{}
	if n, err := backfill(e.ctx, en, rec2); err != nil || n != 0 {
		t.Fatalf("after extraction: %d %v", n, err)
	}
}

func TestEnrichPeriodicJobsFollowConfiguredTiers(t *testing.T) {
	d := &Deps{Cfg: config.Default()}
	if jobs, err := enrichPeriodicJobs(d); err != nil || len(jobs) != 0 {
		t.Fatalf("no tiers: %d %v", len(jobs), err)
	}
	d.Extra = map[string]any{ExtraOllama: &fakeCompleter{provider: llm.ProviderOllama}}
	if jobs, _ := enrichPeriodicJobs(d); len(jobs) != 1 {
		t.Fatalf("ollama only: %d", len(jobs))
	}
	d.Extra[ExtraClaude] = &fakeCompleter{provider: llm.ProviderClaude}
	if jobs, _ := enrichPeriodicJobs(d); len(jobs) != 2 { // sweeper + backfill (no SDK client: no batch tick)
		t.Fatalf("ollama + fake claude: %d", len(jobs))
	}
	cfg := config.Default()
	cfg.Env.AnthropicAPIKey = "k"
	c, err := llm.NewClaudeClient(cfg, new(pgxpool.Pool), nil)
	if err != nil {
		t.Fatal(err)
	}
	d.Extra[ExtraClaude] = c
	if jobs, _ := enrichPeriodicJobs(d); len(jobs) != 3 {
		t.Fatalf("all tiers: %d", len(jobs))
	}
}
