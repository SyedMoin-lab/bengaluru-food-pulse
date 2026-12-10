// Package api serves the JSON REST API and the SSE event stream on a plain
// net/http ServeMux with Go 1.22+ method and wildcard patterns.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/events"
	"food-pulse/api/internal/jobs"
)

// Server holds handler dependencies.
type Server struct {
	Cfg   config.Config
	Pool  *pgxpool.Pool
	Log   *slog.Logger
	River *jobs.Client // insert-capable River client (may be nil in tests)
	Jobs  *jobs.Deps

	// Extra carries area-owned dependencies (planner, event hub, LLM clients)
	// set by main.go before Handler is called.
	Extra map[string]any

	// Hub fans out crawl_events notifications to GET /api/events streams.
	// nil: the endpoint answers 503.
	Hub *events.Hub

	// Now is the clock (tests override it); nil means time.Now.
	Now func() time.Time

	// imageLookup and allowLoopback are test hooks for the image proxy: a
	// resolver override and permission to dial loopback addresses.
	imageLookup   func(ctx context.Context, host string) ([]net.IPAddr, error)
	allowLoopback bool

	mux *http.ServeMux
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// AllowedOrigin is the only origin CORS allows (the Next.js dev server).
const AllowedOrigin = "http://localhost:3000"

// Handler builds the mux with every route and wraps it in middleware.
func (s *Server) Handler() http.Handler {
	if s.Extra == nil {
		s.Extra = map[string]any{}
	}
	s.mux = http.NewServeMux()
	s.routes()
	return s.recoverer(s.logRequests(s.cors(s.mux)))
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") == AllowedOrigin {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", AllowedOrigin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Last-Event-ID")
			h.Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Flush lets SSE handlers flush through the recorder.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		s.Log.Info("http request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"bytes", rec.bytes, "duration_ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.Log.Error("panic in handler", "panic", v, "stack", string(debug.Stack()))
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// JSON helpers ------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

type errorBody struct {
	Error string `json:"error"`
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorBody{Error: msg})
}

// FieldError is one validation problem.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type validationBody struct {
	Error   string       `json:"error"`
	Details []FieldError `json:"details"`
}

// writeValidation answers 422 with every problem found.
func writeValidation(w http.ResponseWriter, details []FieldError) {
	writeJSON(w, http.StatusUnprocessableEntity, validationBody{Error: "validation failed", Details: details})
}

// writeDecodeError answers 400 for a malformed body.
func writeDecodeError(w http.ResponseWriter, err error) {
	writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
}

// writeDBError maps db.ErrNotFound to 404 and anything else to 500.
func (s *Server) writeDBError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// decodeJSON reads a JSON body (max 1 MiB) and rejects unknown fields.
func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	return nil
}

// pathID parses a positive int64 path wildcard.
func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}
