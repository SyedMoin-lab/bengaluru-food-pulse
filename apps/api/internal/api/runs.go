package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/jobs"
	"bengaluru-food-pulse/api/internal/model"
)

// runNowBody is the optional body of POST /api/runs ("Run collection").
// Without platforms every enabled target runs, within its own budget and
// the platform limits.
type runNowBody struct {
	Platforms []string `json:"platforms"`
}

func (s *Server) handleRunNow(w http.ResponseWriter, r *http.Request) {
	var b runNowBody
	if err := decodeJSON(r, &b); err != nil && !errors.Is(err, io.EOF) {
		writeDecodeError(w, err)
		return
	}
	var platforms []model.Platform
	for _, p := range b.Platforms {
		if !model.ValidPlatform(p) {
			writeValidation(w, []FieldError{{"platforms", "platform " + strconv.Quote(p) + " must be reddit or instagram"}})
			return
		}
		platforms = append(platforms, model.Platform(p))
	}
	if s.River == nil {
		writeError(w, http.StatusServiceUnavailable, "job queue not available")
		return
	}
	run, res, err := jobs.LaunchRun(r.Context(), s.River, s.Jobs, jobs.LaunchOpts{
		Trigger: model.TriggerManual, Platforms: platforms,
	})
	if err != nil {
		s.Log.Error("run collection failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not start run")
		return
	}
	s.Log.Info("run collection", "run_id", run.ID, "enqueued", res.Enqueued, "duplicates", res.Duplicates)
	writeJSON(w, http.StatusAccepted, map[string]any{"run": run, "enqueued": res.Enqueued, "duplicates": res.Duplicates})
}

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
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "job_counts": extra.JobCounts})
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
