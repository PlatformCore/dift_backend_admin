package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/observability-control/internal/alert"
	"github.com/observability-control/internal/collector"
	"github.com/observability-control/internal/metrics"
	"go.uber.org/zap"
)

// ── Shared response helpers ───────────────────────────────────────────────────

type APIResponse struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
	Error   string `json:"error,omitempty"`
}

func respond(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

func respondError(w http.ResponseWriter, status int, msg string) {
	respond(w, status, APIResponse{Status: "error", Error: msg})
}

func respondOK(w http.ResponseWriter, data any) {
	respond(w, http.StatusOK, APIResponse{Status: "ok", Data: data})
}

// ── Log Handler ───────────────────────────────────────────────────────────────

type LogHandler struct {
	col     *collector.Collector
	log     *zap.Logger
	metrics *metrics.Registry
}

func NewLogHandler(col *collector.Collector, log *zap.Logger, m *metrics.Registry) *LogHandler {
	return &LogHandler{col: col, log: log, metrics: m}
}

// Ingest handles POST /api/v1/logs
func (h *LogHandler) Ingest(w http.ResponseWriter, r *http.Request) {
	var entry collector.LogEntry
	if err := json.NewDecoder(r.Body).Decode(&entry); err != nil {
		respondError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	if entry.Source == "" {
		entry.Source = "http"
	}

	h.col.IngestLog(&entry)
	respond(w, http.StatusAccepted, APIResponse{Status: "accepted"})
}

// IngestBatch handles POST /api/v1/logs/batch
func (h *LogHandler) IngestBatch(w http.ResponseWriter, r *http.Request) {
	var entries []collector.LogEntry
	if err := json.NewDecoder(r.Body).Decode(&entries); err != nil {
		respondError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(entries) > 10000 {
		respondError(w, http.StatusRequestEntityTooLarge, "max batch size is 10000")
		return
	}

	for i := range entries {
		e := entries[i]
		if e.Timestamp.IsZero() {
			e.Timestamp = time.Now().UTC()
		}
		if e.Source == "" {
			e.Source = "http-batch"
		}
		h.col.IngestLog(&e)
	}

	respond(w, http.StatusAccepted, APIResponse{
		Status:  "accepted",
		Message: fmt.Sprintf("%d entries queued", len(entries)),
	})
}

// Query handles GET /api/v1/logs/query
// Params: q, start, end, limit, level, tenant_id
func (h *LogHandler) Query(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// In production: forward to Loki query API
	respondOK(w, map[string]any{
		"query":  q.Get("q"),
		"note":   "proxied to Loki — implement loki.QueryLogs()",
		"result": []any{},
	})
}

// Stream handles GET /api/v1/logs/stream (Server-Sent Events)
func (h *LogHandler) Stream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		respondError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ctx := r.Context()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	// Send a heartbeat comment every 2s to keep connection alive
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			fmt.Fprintf(w, ": heartbeat %s\n\n", t.Format(time.RFC3339))
			flusher.Flush()
		}
	}
}

// ── Metrics Handler ───────────────────────────────────────────────────────────

type MetricsHandler struct {
	col     *collector.Collector
	log     *zap.Logger
	metrics *metrics.Registry
}

func NewMetricsHandler(col *collector.Collector, log *zap.Logger, m *metrics.Registry) *MetricsHandler {
	return &MetricsHandler{col: col, log: log, metrics: m}
}

func (h *MetricsHandler) Query(w http.ResponseWriter, r *http.Request) {
	// Proxy to Prometheus instant query
	respondOK(w, map[string]any{"note": "proxy to Prometheus /api/v1/query"})
}

func (h *MetricsHandler) QueryRange(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"note": "proxy to Prometheus /api/v1/query_range"})
}

func (h *MetricsHandler) CreateTarget(w http.ResponseWriter, r *http.Request) {
	var target collector.ScrapeTargetDTO
	if err := json.NewDecoder(r.Body).Decode(&target); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respond(w, http.StatusCreated, APIResponse{Status: "created", Data: target})
}

func (h *MetricsHandler) ListTargets(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"targets": []any{}})
}

func (h *MetricsHandler) DeleteTarget(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	respondOK(w, map[string]string{"deleted": name})
}

// ── Trace Handler ─────────────────────────────────────────────────────────────

type TraceHandler struct {
	col *collector.Collector
	log *zap.Logger
}

func NewTraceHandler(col *collector.Collector, log *zap.Logger) *TraceHandler {
	return &TraceHandler{col: col, log: log}
}

func (h *TraceHandler) Ingest(w http.ResponseWriter, r *http.Request) {
	var spans []collector.Span
	if err := json.NewDecoder(r.Body).Decode(&spans); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	for i := range spans {
		h.col.IngestSpan(&spans[i])
	}
	respond(w, http.StatusAccepted, APIResponse{Status: "accepted", Message: fmt.Sprintf("%d spans", len(spans))})
}

func (h *TraceHandler) Get(w http.ResponseWriter, r *http.Request) {
	traceID := chi.URLParam(r, "trace_id")
	// Proxy to Tempo
	respondOK(w, map[string]string{"trace_id": traceID, "note": "proxy to Tempo /api/traces/{traceID}"})
}

func (h *TraceHandler) Search(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"note": "proxy to Tempo /api/search", "traces": []any{}})
}

// ── Alert Handler ─────────────────────────────────────────────────────────────

type AlertHandler struct {
	engine  *alert.Engine
	log     *zap.Logger
	metrics *metrics.Registry
}

func NewAlertHandler(engine *alert.Engine, log *zap.Logger, m *metrics.Registry) *AlertHandler {
	return &AlertHandler{engine: engine, log: log, metrics: m}
}

// List active alerts
func (h *AlertHandler) List(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"alerts": []any{}})
}

// Fire injects a manual alert
func (h *AlertHandler) Fire(w http.ResponseWriter, r *http.Request) {
	var a alert.Alert
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.StartsAt = time.Now().UTC()
	a.State = alert.StateFiring
	if err := h.engine.FireRaw(r.Context(), &a); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respond(w, http.StatusAccepted, APIResponse{Status: "fired"})
}

func (h *AlertHandler) ListRules(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"rules": []any{}})
}

func (h *AlertHandler) ReloadRules(w http.ResponseWriter, r *http.Request) {
	if err := h.engine.ReloadRules(); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "rules reloaded"})
}

func (h *AlertHandler) History(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"history": []any{}})
}

func (h *AlertHandler) ListSilences(w http.ResponseWriter, r *http.Request) {
	respondOK(w, map[string]any{"silences": []any{}})
}

type SilenceRequest struct {
	AlertName string            `json:"alert_name"`
	Matchers  map[string]string `json:"matchers"`
	StartsAt  time.Time         `json:"starts_at"`
	EndsAt    time.Time         `json:"ends_at"`
	CreatedBy string            `json:"created_by"`
	Comment   string            `json:"comment"`
}

func (h *AlertHandler) CreateSilence(w http.ResponseWriter, r *http.Request) {
	var req SilenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respond(w, http.StatusCreated, APIResponse{Status: "created", Data: req})
}

func (h *AlertHandler) DeleteSilence(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	respondOK(w, map[string]string{"deleted_silence": id})
}
