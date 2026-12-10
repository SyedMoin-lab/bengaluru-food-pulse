package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/jobs"
	"food-pulse/api/internal/model"
)

type runNowBody struct {
	Platforms []string `json:"platforms"`
	TargetIDs []int64  `json:"target_ids"`
	MaxPages  *int     `json:"max_pages"`
	MaxItems  *int     `json:"max_items"`
}

func (s *Server) platformAllowed(p string) bool {
	for _, a := range s.Cfg.Planner.PlatformAllowlist {
		if a == p {
			return true
		}
	}
	return false
}

// clampLimit returns v clamped to [1, limit] (limit <= 0: no upper bound) and
// whether it changed. 0 means "use the target's budget" and is kept.
func clampLimit(v, limit int) (int, bool) {
	if v <= 0 {
		return 0, v != 0
	}
	if limit > 0 && v > limit {
		return limit, true
	}
	return v, false
}

// POST /api/runs: "Run now". 202 with the run and what was enqueued.
func (s *Server) handleRunNow(w http.ResponseWriter, r *http.Request) {
	var b runNowBody
	if err := decodeJSON(r, &b); err != nil && !errors.Is(err, io.EOF) {
		writeDecodeError(w, err)
		return
	}
	var errs []FieldError
	var platforms []model.Platform
	for _, p := range b.Platforms {
		if !s.platformAllowed(p) {
			errs = append(errs, FieldError{"platforms", "platform " + strconv.Quote(p) + " is not in the allowlist"})
			continue
		}
		platforms = append(platforms, model.Platform(p))
	}
	for _, id := range b.TargetIDs {
		if id <= 0 {
			errs = append(errs, FieldError{"target_ids", "ids must be positive"})
			break
		}
	}
	if b.MaxPages != nil && *b.MaxPages < 0 {
		errs = append(errs, FieldError{"max_pages", "must be >= 0"})
	}
	if b.MaxItems != nil && *b.MaxItems < 0 {
		errs = append(errs, FieldError{"max_items", "must be >= 0"})
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if s.River == nil {
		writeError(w, http.StatusServiceUnavailable, "job queue not available")
		return
	}
	clamped := map[string]int{}
	var maxPages, maxItems int
	if b.MaxPages != nil {
		var c bool
		if maxPages, c = clampLimit(*b.MaxPages, s.Cfg.Planner.MaxPagesPerTarget); c {
			clamped["max_pages"] = maxPages
		}
	}
	if b.MaxItems != nil {
		var c bool
		if maxItems, c = clampLimit(*b.MaxItems, s.Cfg.Planner.MaxItemsPerTarget); c {
			clamped["max_items"] = maxItems
		}
	}
	// Restrict to allowlisted platforms even when none were named.
	if len(platforms) == 0 {
		for _, p := range s.Cfg.Planner.PlatformAllowlist {
			platforms = append(platforms, model.Platform(p))
		}
	}
	run, res, err := jobs.LaunchRun(r.Context(), s.River, s.Jobs, jobs.LaunchOpts{
		Trigger: model.TriggerManual, TargetIDs: b.TargetIDs, Platforms: platforms, MaxPages: maxPages, MaxItems: maxItems,
	})
	if err != nil {
		s.Log.Error("run now failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not start run")
		return
	}
	s.Log.Info("run now", "run_id", run.ID, "enqueued", res.Enqueued, "duplicates", res.Duplicates)
	writeJSON(w, http.StatusAccepted, map[string]any{"run": run, "enqueued": res.Enqueued, "duplicates": res.Duplicates, "clamped": clamped})
}

// GET /api/runs?limit=&before_id=
func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := intParam(q.Get("limit"), 50, 1, 200)
	if err != nil {
		writeValidation(w, []FieldError{{"limit", err.Error()}})
		return
	}
	before, _ := strconv.ParseInt(q.Get("before_id"), 10, 64)
	runs, err := db.ListRuns(r.Context(), s.Pool, limit, before)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	if runs == nil {
		runs = []db.Run{}
	}
	var next *int64
	if len(runs) == limit {
		id := runs[len(runs)-1].ID
		next = &id
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "next_before_id": next})
}

// GET /api/runs/{id}
func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid run id")
		return
	}
	run, err := db.GetRun(r.Context(), s.Pool, id)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	extra, err := db.GetRunExtra(r.Context(), s.Pool, id)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "purpose": extra.Purpose, "prompt_id": extra.PromptID,
		"prompt_sha256": extra.PromptSHA256, "job_counts": extra.JobCounts})
}

// GET /api/runs/{id}/jobs
func (s *Server) handleRunJobs(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid run id")
		return
	}
	if _, err := db.GetRun(r.Context(), s.Pool, id); err != nil {
		s.writeDBError(w, r, err)
		return
	}
	js, err := db.ListCrawlJobs(r.Context(), s.Pool, id)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	if js == nil {
		js = []db.CrawlJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"run_id": id, "jobs": js})
}

// intParam parses an optional integer query parameter within [lo, hi].
func intParam(v string, def, lo, hi int) (int, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, errors.New("must be an integer")
	}
	if n < lo || n > hi {
		return 0, errors.New("must be between " + strconv.Itoa(lo) + " and " + strconv.Itoa(hi))
	}
	return n, nil
}
