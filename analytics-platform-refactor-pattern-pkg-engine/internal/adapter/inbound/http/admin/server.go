package admin

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"analytics/internal/analytics"
	"analytics/internal/ingestion"
	"analytics/pkg/metrics"
)

type RuntimeConfig struct {
	FraudMinScore       float64  `json:"fraud_min_score"`
	WebhookURLs         []string `json:"webhook_urls"`
	AnomalyAlertEnabled bool     `json:"anomaly_alert_enabled"`
}

type AdminServer struct {
	engine   *analytics.EngineObservability
	builder  *analytics.ReportBuilderObservability
	pipeline *ingestion.Pipeline
	apiKey   string
	cfg      RuntimeConfig
	mux      *http.ServeMux
}

func NewAdminServer(engine *analytics.EngineObservability, pipeline *ingestion.Pipeline, apiKey string) *AdminServer {
	s := &AdminServer{
		engine:   engine,
		builder:  analytics.NewReportBuilderObservability(engine),
		pipeline: pipeline,
		apiKey:   apiKey,
		cfg:      RuntimeConfig{FraudMinScore: 0.5, AnomalyAlertEnabled: true},
		mux:      http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *AdminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *AdminServer) routes() {
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.apiKey != "" && r.Header.Get("X-Admin-API-Key") != s.apiKey && r.URL.Query().Get("api_key") != s.apiKey {
				jsonErr(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}

	s.mux.HandleFunc("GET /admin/health", s.handleHealth)
	s.mux.HandleFunc("GET /admin/metrics/business", auth(metrics.Default.Handler()))
	s.mux.HandleFunc("GET /admin/reports", auth(s.handleAllReports))
	s.mux.HandleFunc("GET /admin/reports/{category}", auth(s.handleReportsByCategory))
	s.mux.HandleFunc("GET /admin/analytics/kpi", auth(s.handleKPI))
	s.mux.HandleFunc("GET /admin/analytics/fraud", auth(s.handleFraud))
	s.mux.HandleFunc("GET /admin/analytics/leakage", auth(s.handleLeakage))
	s.mux.HandleFunc("GET /admin/analytics/churn", auth(s.handleChurn))
	s.mux.HandleFunc("GET /admin/analytics/forecast", auth(s.handleForecast))
	s.mux.HandleFunc("GET /admin/analytics/correlation", auth(s.handleCorrelation))
	s.mux.HandleFunc("GET /admin/analytics/risk-matrix", auth(s.handleRiskMatrix))
	s.mux.HandleFunc("GET /admin/analytics/trip/heatmap", auth(s.handleTripHeatmap))
	s.mux.HandleFunc("GET /admin/observability/services", auth(s.handleServiceHealth))
	s.mux.HandleFunc("GET /admin/metrics/ingestion", auth(s.handleIngestionMetrics))
	s.mux.HandleFunc("GET /admin/config", auth(s.handleGetConfig))
	s.mux.HandleFunc("PUT /admin/config", auth(s.handleUpdateConfig))
	s.mux.HandleFunc("POST /admin/events/ingest", auth(s.handleIngest))
}

func (s *AdminServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]any{"status": "ok", "time": time.Now(), "engine": "observability-elite"})
}

func (s *AdminServer) handleAllReports(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.builder.BuildAll())
}

func (s *AdminServer) handleReportsByCategory(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.builder.BuildByCategory(r.PathValue("category")))
}

func (s *AdminServer) handleKPI(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	if window == "" {
		window = "5m"
	}
	jsonOK(w, s.engine.KPIStream.LiveDashboard(window, time.Now()))
}

func (s *AdminServer) handleFraud(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]any{"cases": s.engine.Fraud.RecentCases(100, s.cfg.FraudMinScore), "signals": s.engine.Fraud.SignalBreakdown()})
}

func (s *AdminServer) handleLeakage(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]any{"total": s.engine.Leakage.TotalLeakage(), "top_orders": s.engine.Leakage.TopLeakageOrders(50)})
}

func (s *AdminServer) handleChurn(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	jsonOK(w, map[string]any{"drivers": s.engine.Churn.AtRisk(now, 0.55, "driver"), "users": s.engine.Churn.AtRisk(now, 0.55, "user")})
}

func (s *AdminServer) handleForecast(w http.ResponseWriter, r *http.Request) {
	pts, lo, hi := s.engine.Forecast.GlobalForecast(12)
	jsonOK(w, map[string]any{"points": pts, "lower": lo, "upper": hi, "volatile": s.engine.Forecast.TopVolatileSeries(10)})
}

func (s *AdminServer) handleCorrelation(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]any{"matrix": s.engine.Correlation.CorrelationMatrix(time.Now()), "chains": s.engine.Correlation.TopCausalChains(20)})
}

func (s *AdminServer) handleRiskMatrix(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, []map[string]any{
		{"name": "fraud", "risk": "high", "count": len(s.engine.Fraud.RecentCases(100, 0.5))},
		{"name": "leakage", "risk": "medium", "amount": s.engine.Leakage.TotalLeakage()},
	})
}

func (s *AdminServer) handleTripHeatmap(w http.ResponseWriter, r *http.Request) {
	ts := s.engine.Trip.Overall()
	rows := make([]map[string]any, 24)
	for i := 0; i < 24; i++ {
		rows[i] = map[string]any{"hour": i, "label": two(i) + ":00", "count": ts.ByHour[i]}
	}
	jsonOK(w, rows)
}

func (s *AdminServer) handleServiceHealth(w http.ResponseWriter, r *http.Request) {
	services := s.engine.Observability.TopUnhealthyServices(50)
	jsonOK(w, map[string]any{"services": services})
}

func (s *AdminServer) handleIngestionMetrics(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.pipeline.Metrics().Snapshot())
}

func (s *AdminServer) handleGetConfig(w http.ResponseWriter, r *http.Request) { jsonOK(w, s.cfg) }

func (s *AdminServer) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&s.cfg); err != nil {
		jsonErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonOK(w, s.cfg)
}

func (s *AdminServer) handleIngest(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := s.pipeline.Ingest(r.Context(), readAll(r)); err != nil {
		jsonErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func jsonOK(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func jsonErr(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
func readAll(r *http.Request) []byte {
	var b strings.Builder
	buf := make([]byte, 8192)
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			b.Write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	return []byte(b.String())
}
func two(i int) string {
	if i < 10 {
		return "0" + string(rune('0'+i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}
