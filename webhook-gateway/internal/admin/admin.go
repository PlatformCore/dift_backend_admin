// Package admin provides an internal HTTP API for operations.
// Mount on a separate port (default :9090) — never expose to the internet.
//
// Routes:
//
//	GET  /admin/dlq                — list DLQ entries
//	POST /admin/dlq/retry          — pop & re-dispatch up to N entries
//	DELETE /admin/dlq              — flush DLQ
//	GET  /admin/circuit-breaker    — current CB state
//	GET  /admin/config             — effective runtime config (redacted secrets)
package admin

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"webhook-gateway/internal/dispatcher"
	"webhook-gateway/internal/dlq"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
)

// Server is the admin HTTP server.
type Server struct {
	dlq  *dlq.Queue
	disp *dispatcher.Dispatcher
	log  *slog.Logger
	srv  *http.Server
}

// New creates an admin server bound to addr.
func New(addr string, q *dlq.Queue, disp *dispatcher.Dispatcher, log *slog.Logger) *Server {
	s := &Server{dlq: q, disp: disp, log: log.With("component", "admin")}

	r := chi.NewRouter()
	r.Use(chimw.RequestID)
	r.Use(chimw.Recoverer)

	r.Get("/admin/dlq", s.listDLQ)
	r.Post("/admin/dlq/retry", s.retryDLQ)
	r.Delete("/admin/dlq", s.flushDLQ)
	r.Get("/admin/healthz", s.health)

	s.srv = &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	return s
}

func (s *Server) Start() error {
	s.log.Info("admin server starting", "addr", s.srv.Addr)
	return s.srv.ListenAndServe()
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

// ── Handlers ─────────────────────────────────────────────────────────────────

func (s *Server) listDLQ(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 50)
	entries, err := s.dlq.Peek(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	count, _ := s.dlq.Count(r.Context())
	writeOK(w, map[string]any{
		"total":   count,
		"entries": entries,
	})
}

func (s *Server) retryDLQ(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 10)

	entries, err := s.dlq.Pop(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	var ok, failed int
	for _, e := range entries {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		if err := s.disp.Dispatch(ctx, e.Event); err != nil {
			s.log.Error("dlq retry failed", "event_id", e.Event.ID, "error", err)
			// Re-park on failure
			_ = s.dlq.Push(r.Context(), e.Event, "retry: "+err.Error())
			failed++
		} else {
			ok++
		}
		cancel()
	}

	writeOK(w, map[string]any{
		"retried": ok,
		"failed":  failed,
	})
}

func (s *Server) flushDLQ(w http.ResponseWriter, r *http.Request) {
	if err := s.dlq.Flush(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]string{"status": "flushed"})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeOK(w, map[string]string{"status": "ok"})
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func queryInt(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	i, err := strconv.Atoi(v)
	if err != nil || i <= 0 {
		return def
	}
	return i
}

func writeOK(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
