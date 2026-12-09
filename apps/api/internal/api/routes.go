package api

func (s *Server) routes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)

	s.mux.HandleFunc("POST /api/runs", s.handleRunNow)
	s.mux.HandleFunc("GET /api/runs", s.handleListRuns)
	s.mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	s.mux.HandleFunc("GET /api/runs/{id}/jobs", s.handleRunJobs)
	s.mux.HandleFunc("GET /api/quotas", s.handleQuotas)
	s.mux.HandleFunc("GET /api/budget", s.handleBudget)

	s.mux.HandleFunc("GET /api/items", s.handleListItems)
	s.mux.HandleFunc("GET /api/items/{id}", s.handleGetItem)
	s.mux.HandleFunc("GET /api/snapshots/{id}", s.handleGetSnapshot)
	s.mux.HandleFunc("GET /api/restaurants", s.handleListRestaurants)
	s.mux.HandleFunc("GET /api/mentions", s.handleListMentions)
}
