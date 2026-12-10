package api

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// heartbeatEvery is the SSE comment heartbeat period (tests shorten it).
var heartbeatEvery = 15 * time.Second

// GET /api/events?run_id=: Server-Sent Events from the crawl_events channel.
// Frames: "id: <n>\nevent: <type>\ndata: <json>\n\n"; ": heartbeat" every
// 15s. The stream ends when the client disconnects or the hub stops (server
// shutdown), so http.Server.Shutdown never waits on an open stream.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if s.Hub == nil {
		writeError(w, http.StatusServiceUnavailable, "event stream not available")
		return
	}
	var runFilter int64
	if v := r.URL.Query().Get("run_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			writeValidation(w, []FieldError{{"run_id", "must be a positive integer"}})
			return
		}
		runFilter = id
	}
	rc := http.NewResponseController(w)
	sub := s.Hub.Subscribe()
	defer sub.Close()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}
	s.Log.Info("sse subscriber connected", "run_id", runFilter)

	tick := time.NewTicker(heartbeatEvery)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			s.Log.Info("sse subscriber disconnected", "run_id", runFilter, "dropped", sub.Dropped())
			return
		case <-s.Hub.Done():
			return
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case m, ok := <-sub.C:
			if !ok {
				return
			}
			if runFilter != 0 && m.RunID != runFilter {
				continue
			}
			if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", m.FormatID(), m.Type, m.Data); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}
