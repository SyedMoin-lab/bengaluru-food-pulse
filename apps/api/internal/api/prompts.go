package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/jobs"
	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/llm/planner"
	"food-pulse/api/internal/model"
	"food-pulse/api/prompts"
)

const maxPromptChars = 2000

// completers returns the planner's completers from Extra (see
// planner.ExtraCompletersKey; set in cmd/server/wire.go).
func (s *Server) completers() []llm.JSONCompleter { return planner.CompletersFrom(s.Extra) }

type planBody struct {
	Prompt string `json:"prompt"`
}

// POST /api/prompts/plan {prompt}: create a draft prompt run, ask the
// planner for a crawl plan, validate it and store plan, plan_hash and
// estimates. 201 with the draft; 422 when the plan fails validation (the run
// is marked failed); 503 when no planner LLM is configured or the budget is
// exhausted; 502 when the LLM call fails.
func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	var b planBody
	if err := decodeJSON(r, &b); err != nil {
		writeDecodeError(w, err)
		return
	}
	text := strings.TrimSpace(b.Prompt)
	if text == "" || utf8.RuneCountInString(b.Prompt) > maxPromptChars {
		writeValidation(w, []FieldError{{"prompt", "required, at most 2000 characters"}})
		return
	}
	cs := s.completers()
	if len(cs) == 0 {
		writeError(w, http.StatusServiceUnavailable,
			"no planner LLM is configured: set ANTHROPIC_API_KEY (Claude) or OLLAMA_URL and OLLAMA_MODEL (local Ollama) in .env and restart")
		return
	}
	ctx := r.Context()
	pr, err := prompts.Get(planner.PromptID)
	if err != nil {
		s.Log.Error("planner prompt missing", "err", err)
		writeError(w, http.StatusInternalServerError, "planner prompt missing")
		return
	}
	// The run row comes first so the LLM ledger can reference it.
	run, err := db.CreateDraftPromptRun(ctx, s.Pool, b.Prompt, s.Cfg.Planner.RunCapUSD, pr.ID, pr.SHA256)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	log := s.Log.With("run_id", run.ID)
	regions, err := db.ListRegions(ctx, s.Pool)
	if err != nil {
		_ = db.FailDraftRun(ctx, s.Pool, run.ID, map[string]any{"stage": "regions", "error": err.Error()})
		s.writeDBError(w, r, err)
		return
	}
	now := s.now()
	pl := &planner.Planner{Completers: cs, Cfg: s.Cfg, Log: s.Log}
	resp, attempts, err := pl.Complete(ctx, planner.Request{
		UserRequest: b.Prompt, Today: s.Cfg.Day(now).Format("2006-01-02"), Regions: regions, RunID: run.ID,
	})
	if err != nil {
		_ = db.FailDraftRun(ctx, s.Pool, run.ID, map[string]any{"stage": "planner", "error": err.Error(), "attempts": attempts})
		log.Warn("planner failed", "err", err)
		switch {
		case errors.Is(err, planner.ErrNoCompleter):
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "no planner LLM is configured (every completer reported not configured)", "run_id": run.ID, "attempts": attempts})
		case errors.Is(err, planner.ErrBudget):
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "LLM budget exhausted; try again after IST midnight", "run_id": run.ID, "attempts": attempts})
		default:
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "planner call failed: " + err.Error(), "run_id": run.ID, "attempts": attempts})
		}
		return
	}
	plan, validation, err := planner.Validate(s.Cfg, regions, resp.Output, now)
	if err != nil {
		var ip *planner.InvalidPlanError
		if !errors.As(err, &ip) {
			s.writeDBError(w, r, err)
			return
		}
		_ = db.FailDraftRun(ctx, s.Pool, run.ID, map[string]any{"stage": "validation", "problems": ip.Problems,
			"validation": ip.Validation, "model_output": json.RawMessage(resp.Output), "provider": resp.Provider, "model": resp.Model,
			"planner_cost_usd": resp.CostUSD})
		log.Info("plan rejected", "problems", len(ip.Problems))
		details := make([]FieldError, 0, len(ip.Problems))
		for _, p := range ip.Problems {
			details = append(details, FieldError{p.Field, p.Message})
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the planner's plan failed validation", "details": details,
			"run_id": run.ID, "validation": ip.Validation})
		return
	}
	hash, err := planner.Hash(plan)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	var price *planner.Price
	if mp, err := db.GetModelPrice(ctx, s.Pool, planner.EstimateModel); err == nil {
		price = &planner.Price{Model: planner.EstimateModel, InputPerMTok: mp.InputPerMTok, OutputPerMTok: mp.OutputPerMTok}
	} else if !errors.Is(err, db.ErrNotFound) {
		s.writeDBError(w, r, err)
		return
	}
	est := planner.Estimate(s.Cfg, plan, price, resp.CostUSD)
	run, err = db.SavePlan(ctx, s.Pool, run.ID, plan, hash, est, map[string]any{
		"planner": map[string]any{"provider": resp.Provider, "model": resp.Model, "cost_usd": resp.CostUSD, "usage": resp.Usage,
			"ledger_id": resp.LedgerID, "attempts": attempts},
		"validation": validation,
	})
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	log.Info("plan drafted", "provider", resp.Provider, "targets", plan.Targets(), "plan_hash", hash)
	writeJSON(w, http.StatusCreated, map[string]any{"run": run, "plan": plan, "plan_hash": hash, "validation": validation, "estimates": est})
}

type approvedTarget struct {
	Target  model.Target `json:"target"`
	Created bool         `json:"created"`
}

type approveError struct {
	status int
	msg    string
}

func (e *approveError) Error() string { return e.msg }

// POST /api/prompts/{runId}/approve: in ONE transaction lock the draft run,
// re-check plan_hash, create or reuse a target for every planned item (new
// targets start disabled so they never join the schedule by themselves), set
// approved_at and enqueue the fetch jobs. 202 with the run and targets; 409
// when the run is not a draft prompt run or the plan changed.
func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathID(r, "runId")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid run id")
		return
	}
	if s.River == nil {
		writeError(w, http.StatusServiceUnavailable, "job queue not available")
		return
	}
	ctx := r.Context()
	var res jobs.StartRunResult
	var run db.Run
	var targets []approvedTarget
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		l, err := db.LockRunForApproval(ctx, tx, runID)
		if err != nil {
			return err
		}
		if l.Run.Trigger != model.TriggerPrompt {
			return &approveError{http.StatusConflict, "only prompt runs can be approved (this run's trigger is " + l.Run.Trigger + ")"}
		}
		if l.Run.Status != "draft" {
			return &approveError{http.StatusConflict, "run is " + l.Run.Status + ", not draft"}
		}
		if len(l.PlanJSON) == 0 || l.Run.PlanHash == nil {
			return &approveError{http.StatusConflict, "run has no plan to approve"}
		}
		hash, err := planner.Hash(json.RawMessage(l.PlanJSON))
		if err != nil {
			return err
		}
		if hash != *l.Run.PlanHash {
			return &approveError{http.StatusConflict, "stored plan does not match plan_hash; draft a new plan"}
		}
		var plan planner.Plan
		if err := json.Unmarshal(l.PlanJSON, &plan); err != nil {
			return err
		}
		dateFrom, err := plan.DateFromTime(s.Cfg.Location())
		if err != nil {
			return err
		}
		regionID := &plan.Region.ID
		if plan.Region.ID == 0 {
			regionID = nil
		}
		disabled := false
		pages, items := plan.Limits.MaxPages, plan.Limits.MaxItems
		var rts []jobs.RunTarget
		add := func(platform model.Platform, kind string, values []string) error {
			for _, v := range values {
				t, created, err := db.CreateTarget(ctx, tx, db.NewTarget{Platform: string(platform), Kind: kind, Value: v,
					RegionID: regionID, Enabled: &disabled, BudgetPages: &pages, BudgetItems: &items})
				if err != nil {
					return err
				}
				targets = append(targets, approvedTarget{Target: t, Created: created})
				rts = append(rts, jobs.RunTarget{Target: t, MaxPages: pages, MaxItems: items, DateFrom: dateFrom})
			}
			return nil
		}
		for _, g := range []struct {
			p      model.Platform
			kind   string
			values []string
		}{
			{model.Reddit, model.KindSubreddit, plan.Subreddits},
			{model.YouTube, model.KindQuery, plan.Queries},
			{model.YouTube, model.KindChannel, plan.YouTubeChannels},
			{model.Instagram, model.KindIGAccount, plan.IGAccounts},
			{model.Instagram, model.KindHashtag, plan.Hashtags},
		} {
			if err := add(g.p, g.kind, g.values); err != nil {
				return err
			}
		}
		if err := db.MarkApproved(ctx, tx, runID); err != nil {
			return err
		}
		if res, err = jobs.StartRun(ctx, tx, s.River, s.Jobs, l.Run, rts, false); err != nil {
			return err
		}
		run, err = db.GetRun(ctx, tx, runID)
		return err
	})
	var ae *approveError
	if errors.As(err, &ae) {
		writeError(w, ae.status, ae.msg)
		return
	}
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	s.Log.Info("plan approved", "run_id", runID, "targets", len(targets), "enqueued", res.Enqueued, "duplicates", res.Duplicates)
	writeJSON(w, http.StatusAccepted, map[string]any{"run": run, "targets": targets, "enqueued": res.Enqueued, "duplicates": res.Duplicates})
}
