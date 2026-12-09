package api

import (
	"net/http"
	"time"

	"bengaluru-food-pulse/api/internal/db"
)

type healthResponse struct {
	Status string    `json:"status"`
	DB     db.Health `json:"db"`
	Time   time.Time `json:"time"`
}

// handleHealth: 200 with db.ok=true when Postgres answers, 503 otherwise.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	h := db.CheckHealth(r.Context(), s.Pool)
	resp := healthResponse{Status: "ok", DB: h, Time: time.Now().UTC()}
	status := http.StatusOK
	if !h.OK {
		resp.Status = "degraded"
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, resp)
}
