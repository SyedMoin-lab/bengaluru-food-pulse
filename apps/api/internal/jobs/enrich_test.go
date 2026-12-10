package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/llm"
)

// fakeCompleter returns a fixed reply.
type fakeCompleter struct {
	mu       sync.Mutex
	provider string
	model    string
	out      string
	err      error
	calls    int
	reqs     []llm.JSONRequest
}

func (f *fakeCompleter) Provider() string { return f.provider }
func (f *fakeCompleter) Model() string    { return f.model }
func (f *fakeCompleter) CompleteJSON(_ context.Context, req llm.JSONRequest) (llm.JSONResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.reqs = append(f.reqs, req)
	resp := llm.JSONResponse{Provider: f.provider, Model: f.model, StopReason: "end_turn"}
	if f.err != nil {
		return resp, f.err
	}
	out, err := llm.ValidateJSON(req.Schema, []byte(f.out))
	if err != nil {
		return resp, err
	}
	resp.Output = out
	return resp, nil
}

// recInserter records inserted jobs without a River client.
type recInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{ID: int64(len(r.args))}}, nil
}

func (r *recInserter) claudeJobs() []EnrichLLMArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []EnrichLLMArgs
	for _, a := range r.args {
		if e, ok := a.(EnrichLLMArgs); ok && e.Tier == TierClaude {
			out = append(out, e)
		}
	}
	return out
}

const (
	enrichTitle = "Weekend food crawl"
	enrichBody  = "Tried Meghana Foods last week, the boneless biryani was great. " +
		"Then idli and filter coffee at Brahmins Coffee Bar in Basavanagudi, super cheap."
)

func ollamaReply(conf float64) string {
	b, _ := json.Marshal(map[string]any{"conf": conf, "r": []map[string]any{
		{"n": "Meghana Foods", "a": "Koramangala", "c": "restaurant", "d": []string{"boneless biryani"}, "s": "positive",
			"p": "mid", "e": "Tried Meghanaˆfoods last week", "rg": "Bengaluru", "t": true},
		{"n": "Brahmins Coffee Bar", "a": "Basavanagudi", "c": "cafe", "d": []string{"idli", "filter coffee"}, "s": "positive",
			"p": "budget", "e": "filter coffee at Brahmins Coffee Bar", "rg": "Bengaluru", "t": true},
		{"n": "Ghost Kitchen", "a": "", "c": "cloud_kitchen", "d": []string{}, "s": "neutral",
			"p": "unknown", "e": "the best ghost kitchen in town", "rg": "", "t": false},
	}})
	return string(b)
}

func newTestEnricher(e *e2e, o, c llm.JSONCompleter) (*enricher, *recInserter) {
	e.deps.Extra = map[string]any{ExtraOllama: o, ExtraClaude: c}
	en := newEnricher(e.deps)
	rec := &recInserter{}
	en.inserter = rec
	return en, rec
}

func TestEnrichWorkerEndToEnd(t *testing.T) {
	e := newE2E(t)
	e.restaurant("Meghana Foods", "Koramangala")
	p := newProcessor(e.deps)
	p.inserter = &recInserter{}
	it := e.post("t3_enr1", "bangalore", enrichTitle, enrichBody)
	if r := e.process(p, it.ID, 1, false); r.Outcome != OutcomeProcessed {
		t.Fatalf("process outcome %s", r.Outcome)
	}

	oll := &fakeCompleter{provider: llm.ProviderOllama, model: "qwen2.5:3b", out: ollamaReply(0.4)}
	cla := &fakeCompleter{provider: llm.ProviderClaude, model: "claude-haiku-5-5", out: ollamaReply(0.95)}
	en, rec := newTestEnricher(e, oll, cla)
	args := EnrichLLMArgs{ItemID: it.ID, Version: 1, Tier: TierOllama, RunID: e.runID}

	res, err := en.work(e.ctx, args, 99, rec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != EnrichEscalated || res.Escalated != "ollama_low_confidence" {
		t.Fatalf("outcome %s escalated %q", res.Outcome, res.Escalated)
	}
	if cj := rec.claudeJobs(); len(cj) != 1 || cj[0].ItemID != it.ID || cj[0].RunID != e.runID {
		t.Fatalf("claude jobs %+v", cj)
	}
	// The request carried the datamarked text only in Untrusted.
	if len(oll.reqs) != 1 || oll.reqs[0].Untrusted == "" || oll.reqs[0].System != llm.ExtractPrompt.Text ||
		oll.reqs[0].JobID == nil || *oll.reqs[0].JobID != 99 {
		t.Fatalf("request %+v", oll.reqs)
	}
	if meta := oll.reqs[0].Input.(map[string]any)["item"].(llm.ItemMeta); meta.TargetRegion == "" || meta.Platform != "reddit" {
		t.Fatalf("item meta %+v", meta)
	}

	var conf float64
	var inj bool
	var out string
	if err := e.pool.QueryRow(e.ctx, `SELECT confidence::float8, injection_suspected, output::text FROM extractions
		WHERE item_id = $1 AND item_version = 1 AND method = 'ollama' AND prompt_sha256 = $2`, it.ID, llm.ExtractPrompt.SHA256).
		Scan(&conf, &inj, &out); err != nil {
		t.Fatal(err)
	}
	if conf < 0.39 || conf > 0.41 || inj {
		t.Fatalf("extraction conf %v inj %v", conf, inj)
	}
	var stored llmOutput
	if err := json.Unmarshal([]byte(out), &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Restaurants) != 2 || stored.Dropped != 1 || len(stored.Resolved) != 2 {
		t.Fatalf("stored output %s", out)
	}
	// Meghana: existing approved restaurant, the rule mention agrees.
	var agree bool
	for _, r := range stored.Resolved {
		if r.Name == "Meghana Foods" {
			agree = r.Agreement
		}
	}
	if !agree {
		t.Fatalf("Meghana agreement not set: %s", out)
	}
	// Brahmins Coffee Bar: a new candidate with an ollama mention.
	var status, cat, method string
	var dishes []string
	if err := e.pool.QueryRow(e.ctx, `SELECT r.status, r.category, m.method, m.dishes FROM restaurants r
		JOIN mentions m ON m.restaurant_id = r.id AND m.item_id = $1 WHERE r.name ILIKE 'Brahmins%'`, it.ID).
		Scan(&status, &cat, &method, &dishes); err != nil {
		t.Fatal(err)
	}
	if status == "rejected" || cat != "cafe" || method != "ollama" || len(dishes) != 2 {
		t.Fatalf("candidate %s %s %s %v", status, cat, method, dishes)
	}
	if n := e.count(`SELECT count(*) FROM restaurants WHERE name ILIKE '%ghost%'`); n != 0 {
		t.Fatal("restaurant without evidence was created")
	}

	// Idempotent rerun: no model call, no writes.
	before := e.snapshot()
	res, err = en.work(e.ctx, args, 99, rec)
	if err != nil || res.Outcome != EnrichSkipped || oll.calls != 1 {
		t.Fatalf("rerun: %v %s calls=%d", err, res.Outcome, oll.calls)
	}
	if e.snapshot() != before {
		t.Fatal("rerun changed rows")
	}
	// Applying the same result twice in a transaction also writes nothing.
	it2, _ := db.GetEnrichItem(e.ctx, e.pool, it.ID)
	gaz, _ := en.gaz.Get(e.ctx)
	ex, _ := llm.ParseExtraction(json.RawMessage(ollamaReply(0.4)))
	if err := db.InTx(e.ctx, e.pool, func(tx pgx.Tx) error {
		ar, err := applyExtraction(e.ctx, tx, en.cfg.Confidence, gaz, applyInput{Item: it2, Version: 1, Method: "ollama",
			Model: "qwen2.5:3b", PromptID: llm.ExtractPrompt.ID, PromptSHA: llm.ExtractPrompt.SHA256, Ex: ex})
		if err == nil && ar.Applied {
			t.Error("second apply reported Applied")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if e.snapshot() != before {
		t.Fatal("second apply changed rows")
	}

	// Claude tier, non-prompt run: queued for the Batch API, no call.
	cargs := EnrichLLMArgs{ItemID: it.ID, Version: 1, Tier: TierClaude, RunID: e.runID}
	res, err = en.work(e.ctx, cargs, 100, rec)
	if err != nil || res.Outcome != EnrichBatched || cla.calls != 0 {
		t.Fatalf("claude batch: %v %s calls=%d", err, res.Outcome, cla.calls)
	}
	if n := e.count(`SELECT count(*) FROM llm_batch_pending WHERE item_id = $1 AND version = 1 AND batch_id IS NULL`, it.ID); n != 1 {
		t.Fatalf("pending rows %d", n)
	}

	// Claude tier, prompt run: synchronous call, claude extraction stored.
	prompt := "biryani in Bengaluru"
	pr, err := db.CreateRun(e.ctx, e.pool, db.NewRun{Trigger: "prompt", UserPrompt: &prompt})
	if err != nil {
		t.Fatal(err)
	}
	cargs.RunID = pr.ID
	res, err = en.work(e.ctx, cargs, 101, rec)
	if err != nil || res.Outcome != EnrichApplied || cla.calls != 1 {
		t.Fatalf("claude sync: %v %s calls=%d", err, res.Outcome, cla.calls)
	}
	if n := e.count(`SELECT count(*) FROM extractions WHERE item_id = $1 AND method = 'claude'`, it.ID); n != 1 {
		t.Fatalf("claude extraction rows %d", n)
	}
	if len(rec.claudeJobs()) != 1 {
		t.Fatal("claude tier must not escalate")
	}
}

func TestEnrichEscalationRules(t *testing.T) {
	e := newE2E(t)
	p := newProcessor(e.deps)
	p.inserter = &recInserter{}
	cfg := e.deps.Cfg.LLM
	cfg.CalibrationSampleRate = 0
	cfg.HighValueMinScore = 500
	cfg.OllamaLowConfidence = 0.6

	mk := func(id string, score int) db.EnrichItem {
		it := e.post(id, "bangalore", enrichTitle, enrichBody)
		e.exec(`UPDATE items SET metrics = jsonb_build_object('score', $2::int) WHERE id = $1`, it.ID, score)
		e.process(p, it.ID, 1, false)
		ei, err := db.GetEnrichItem(e.ctx, e.pool, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ei
	}
	low := mk("t3_esc1", 3)
	high := mk("t3_esc2", 1200)
	if r := escalationReason(cfg, low, 0.9); r != "" {
		t.Errorf("confident, low value: %q", r)
	}
	if r := escalationReason(cfg, low, 0.3); r != "ollama_low_confidence" {
		t.Errorf("low confidence: %q", r)
	}
	if high.MetricMax != 1200 {
		t.Fatalf("metric max %v", high.MetricMax)
	}
	if r := escalationReason(cfg, high, 0.9); r != "high_value" {
		t.Errorf("high value: %q", r)
	}
	cfg.CalibrationSampleRate = 1
	if r := escalationReason(cfg, low, 0.9); r != "calibration_sample" {
		t.Errorf("calibration: %q", r)
	}
	// Deterministic and close to the rate.
	n := 0
	for id := range int64(20000) {
		if calibrationSample(id, 0.02) {
			n++
		}
		if calibrationSample(id, 0.02) != calibrationSample(id, 0.02) {
			t.Fatal("not deterministic")
		}
	}
	if n < 300 || n > 500 {
		t.Errorf("sample of 20000 at 2%% = %d", n)
	}

	// Without Claude configured nothing escalates, even at low confidence.
	oll := &fakeCompleter{provider: llm.ProviderOllama, model: "m", out: ollamaReply(0.1)}
	en, rec := newTestEnricher(e, oll, nil)
	res, err := en.work(e.ctx, EnrichLLMArgs{ItemID: low.ID, Version: 1, Tier: TierOllama}, 1, rec)
	if err != nil || res.Outcome != EnrichApplied || len(rec.claudeJobs()) != 0 {
		t.Fatalf("no claude: %v %s %d", err, res.Outcome, len(rec.claudeJobs()))
	}
	// Claude tier off: the job is a no-op.
	res, err = en.work(e.ctx, EnrichLLMArgs{ItemID: low.ID, Version: 1, Tier: TierClaude}, 2, rec)
	if err != nil || res.Outcome != EnrichSkipped {
		t.Fatalf("claude off: %v %s", err, res.Outcome)
	}
}

func TestEnrichWorkerBudgetAndSpendLimit(t *testing.T) {
	e := newE2E(t)
	p := newProcessor(e.deps)
	p.inserter = &recInserter{}
	it := e.post("t3_bud1", "bangalore", enrichTitle, enrichBody)
	e.process(p, it.ID, 1, false)
	prompt := "biryani"
	pr, err := db.CreateRun(e.ctx, e.pool, db.NewRun{Trigger: "prompt", UserPrompt: &prompt})
	if err != nil {
		t.Fatal(err)
	}
	cla := &fakeCompleter{provider: llm.ProviderClaude, model: "claude-haiku-5-5", err: llm.ErrBudgetExhausted}
	oll := &fakeCompleter{provider: llm.ProviderOllama, model: "m", out: ollamaReply(0.9)}
	en, _ := newTestEnricher(e, oll, cla)
	// 2026-12-09 23:30 IST -> next IST midnight + 1m is 31 minutes away.
	en.now = func() time.Time { return time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC) }
	w := &enrichWorker{e: en}
	job := &river.Job[EnrichLLMArgs]{JobRow: &rivertype.JobRow{ID: 7}, Args: EnrichLLMArgs{ItemID: it.ID, Version: 1, Tier: TierClaude, RunID: pr.ID}}
	err = w.Work(e.ctx, job)
	var snooze *rivertype.JobSnoozeError
	if !errors.As(err, &snooze) || snooze.Duration != 31*time.Minute {
		t.Fatalf("budget exhausted: err = %v", err)
	}
	if n := e.count(`SELECT count(*) FROM extractions WHERE item_id = $1 AND method = 'claude'`, it.ID); n != 0 {
		t.Fatal("extraction written without a reply")
	}

	cla.err = llm.ErrSpendLimit
	err = w.Work(e.ctx, job)
	var cancel *rivertype.JobCancelError
	if !errors.As(err, &cancel) {
		t.Fatalf("spend limit: err = %v", err)
	}

	// Ollama down: plain error, River retries.
	oll.err = errors.New("dial tcp 127.0.0.1:11434: connection refused")
	job.Args.Tier = TierOllama
	if err := w.Work(e.ctx, job); err == nil || errors.As(err, &cancel) || errors.As(err, &snooze) {
		t.Fatalf("ollama down: err = %v", err)
	}
}
