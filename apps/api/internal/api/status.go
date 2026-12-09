package api

import (
	"net/http"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

// GET /api/regions: the region tree with aliases.
func (s *Server) handleRegions(w http.ResponseWriter, r *http.Request) {
	flat, err := db.ListRegions(r.Context(), s.Pool)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	tree := db.RegionTree(flat)
	if tree == nil {
		writeJSON(w, http.StatusOK, map[string]any{"regions": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": tree})
}

// GET /api/quotas: today's (IST) quota usage and breaker states.
func (s *Server) handleQuotas(w http.ResponseWriter, r *http.Request) {
	st, err := ratelimit.Status(r.Context(), s.Pool, s.Cfg, s.now())
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// GET /api/budget: today's LLM budget plus the last 7 IST days.
func (s *Server) handleBudget(w http.ResponseWriter, r *http.Request) {
	today := s.Cfg.Day(s.now())
	days, err := db.BudgetDays(r.Context(), s.Pool, today, 7, s.Cfg.Env.LLMDailyCapUSD)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	t := days[len(days)-1]
	writeJSON(w, http.StatusOK, map[string]any{
		"day":           t.Day,
		"cap_usd":       t.CapUSD,
		"reserved_usd":  t.ReservedUSD,
		"spent_usd":     t.SpentUSD,
		"remaining_usd": max(0, t.CapUSD-t.ReservedUSD-t.SpentUSD),
		"last_7_days":   days,
	})
}
