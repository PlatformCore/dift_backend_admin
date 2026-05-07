package public

import (
	"io"
	"net/http"
	"time"

	"analytics/internal/ingestion"
	"analytics/pkg/analyticsguard"
	"analytics/pkg/metrics"
)

type Handler struct {
	pipeline *ingestion.Pipeline
	mux      *http.ServeMux
}

func NewHandler(pipeline *ingestion.Pipeline) *Handler {
	h := &Handler{pipeline: pipeline, mux: http.NewServeMux()}
	h.routes()
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func (h *Handler) routes() {
	h.mux.HandleFunc("GET /health", h.health)
	h.mux.HandleFunc("GET /metrics/business", metrics.Default.Handler())
	h.mux.HandleFunc("POST /events/ingest", h.ingest)
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok","service":"analytics-platform"}`))
}

func (h *Handler) ingest(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, analyticsguard.MaxIngestBytes))
	if err != nil {
		metrics.Default.RecordIngestError("read_error")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := analyticsguard.ValidateIngestPayload(body); err != nil {
		metrics.Default.RecordIngestError("invalid_payload")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.pipeline.Ingest(r.Context(), body); err != nil {
		metrics.Default.RecordIngestError("pipeline_error")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	metrics.Default.RecordIngest(time.Since(start))
	w.WriteHeader(http.StatusAccepted)
}
