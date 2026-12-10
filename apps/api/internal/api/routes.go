package api

// routes registers every endpoint. See docs/API.md for the contract.
func (s *Server) routes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)

	s.mux.HandleFunc("GET /api/targets", s.handleListTargets)
	s.mux.HandleFunc("POST /api/targets", s.handleCreateTarget)
	s.mux.HandleFunc("PATCH /api/targets/{id}", s.handlePatchTarget)

	s.mux.HandleFunc("POST /api/runs", s.handleRunNow)
	s.mux.HandleFunc("GET /api/runs", s.handleListRuns)
	s.mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	s.mux.HandleFunc("GET /api/runs/{id}/jobs", s.handleRunJobs)

	s.mux.HandleFunc("GET /api/regions", s.handleRegions)
	s.mux.HandleFunc("GET /api/quotas", s.handleQuotas)
	s.mux.HandleFunc("GET /api/budget", s.handleBudget)

	s.mux.HandleFunc("GET /api/stats/daily", s.handleDailyStats)
	s.mux.HandleFunc("GET /api/health/rails", s.handleRails)
	s.mux.HandleFunc("GET /api/exceptions", s.handleExceptions)
	s.mux.HandleFunc("GET /api/policy", s.handlePolicy)

	s.mux.HandleFunc("GET /api/items", s.handleListItems)
	s.mux.HandleFunc("GET /api/items/{id}", s.handleGetItem)
	s.mux.HandleFunc("GET /api/snapshots/{id}", s.handleGetSnapshot)
	s.mux.HandleFunc("GET /api/restaurants", s.handleListRestaurants)
	s.mux.HandleFunc("PATCH /api/restaurants/{id}", s.handlePatchRestaurant)
	s.mux.HandleFunc("GET /api/mentions", s.handleListMentions)
	s.mux.HandleFunc("GET /api/review-queue", s.handleReviewQueue)

	s.mux.HandleFunc("GET /api/events", s.handleEvents)

	s.mux.HandleFunc("POST /api/prompts/plan", s.handlePlan)
	s.mux.HandleFunc("POST /api/prompts/{runId}/approve", s.handleApprove)

	s.mux.HandleFunc("GET /api/image-proxy", s.handleImageProxy)
}
