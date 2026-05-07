//go:build legacy
// +build legacy

package admin

// admin_integration.go
//
// Admin Service Integration — bridges the analytics engine to the admin backend:
//   • AdminServer — additional HTTP routes for admin UI
//   • WebSocket hub for real-time dashboard push
//   • Admin auth middleware (JWT/API-key)
//   • Config API — update thresholds, alert rules at runtime
//   • Export API — CSV/JSON report export
//   • Webhook dispatcher — push anomaly/fraud alerts to external systems

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"analytics/internal/analytics"
	"analytics/internal/ingestion"
)

// ═══════════════════════════════════════════════════════════════
//  WebSocket Hub — real-time push to admin dashboard
// ═══════════════════════════════════════════════════════════════

type WSClient struct {
	ID     string
	SendCh chan []byte
	Done   chan struct{}
}

type WSHub struct {
	mu      sync.RWMutex
	clients map[string]*WSClient
}

func NewWSHub() *WSHub {
	return &WSHub{clients: make(map[string]*WSClient)}
}

func (h *WSHub) Register(clientID string) *WSClient {
	c := &WSClient{
		ID:     clientID,
		SendCh: make(chan []byte, 256),
		Done:   make(chan struct{}),
	}
	h.mu.Lock()
	h.clients[clientID] = c
	h.mu.Unlock()
	return c
}

func (h *WSHub) Unregister(clientID string) {
	h.mu.Lock()
	if c, ok := h.clients[clientID]; ok {
		close(c.Done)
		delete(h.clients, clientID)
	}
	h.mu.Unlock()
}

// Broadcast sends a message to all connected admin clients
func (h *WSHub) Broadcast(msg interface{}) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, c := range h.clients {
		select {
		case c.SendCh <- data:
		default: // drop if buffer full
		}
	}
}

// BroadcastAlert sends a typed alert event to all clients
func (h *WSHub) BroadcastAlert(level, category, message string) {
	h.Broadcast(map[string]interface{}{
		"type":      "alert",
		"level":     level,
		"category":  category,
		"message":   message,
		"timestamp": time.Now(),
	})
}

// ═══════════════════════════════════════════════════════════════
//  Runtime Config
// ═══════════════════════════════════════════════════════════════

type RuntimeConfig struct {
	mu sync.RWMutex
	// Fraud thresholds
	FraudMinScore     float64 `json:"fraud_min_score"`
	VelocityMaxOrders int     `json:"velocity_max_orders_per_hour"`
	// Leakage thresholds
	MaxCouponsPerOrder int     `json:"max_coupons_per_order"`
	CommissionRate     float64 `json:"commission_rate"`
	// Alert thresholds
	CancelRateWarnPct float64 `json:"cancel_rate_warn_pct"`
	CancelRateCritPct float64 `json:"cancel_rate_crit_pct"`
	MatchRateMinPct   float64 `json:"match_rate_min_pct"`
	DebtWarnThreshold float64 `json:"debt_warn_threshold"`
	// KPI alert thresholds
	RevenueDropAlertPct float64 `json:"revenue_drop_alert_pct"`
	// Webhook destinations
	WebhookURLs []string `json:"webhook_urls"`
	// Feature flags
	FraudAutoBlock      bool `json:"fraud_auto_block"`
	AnomalyAlertEnabled bool `json:"anomaly_alert_enabled"`
}

func DefaultRuntimeConfig() *RuntimeConfig {
	return &RuntimeConfig{
		FraudMinScore:       0.5,
		VelocityMaxOrders:   8,
		MaxCouponsPerOrder:  1,
		CommissionRate:      0.20,
		CancelRateWarnPct:   10,
		CancelRateCritPct:   20,
		MatchRateMinPct:     80,
		DebtWarnThreshold:   50_000,
		RevenueDropAlertPct: 20,
		FraudAutoBlock:      false,
		AnomalyAlertEnabled: true,
	}
}

// ═══════════════════════════════════════════════════════════════
//  Webhook Dispatcher
// ═══════════════════════════════════════════════════════════════

type WebhookPayload struct {
	Event     string                 `json:"event"`
	Severity  string                 `json:"severity"`
	Timestamp time.Time              `json:"timestamp"`
	Data      map[string]interface{} `json:"data"`
}

type WebhookDispatcher struct {
	cfg    *RuntimeConfig
	client *http.Client
}

func NewWebhookDispatcher(cfg *RuntimeConfig) *WebhookDispatcher {
	return &WebhookDispatcher{
		cfg:    cfg,
		client: &http.Client{Timeout: 5 * time.Second},
	}
}

func (d *WebhookDispatcher) Dispatch(ctx context.Context, payload WebhookPayload) {
	d.cfg.mu.RLock()
	urls := make([]string, len(d.cfg.WebhookURLs))
	copy(urls, d.cfg.WebhookURLs)
	d.cfg.mu.RUnlock()

	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for _, url := range urls {
		go func(u string) {
			req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := d.client.Do(req)
			if err != nil {
				slog.Warn("webhook dispatch failed", "url", u, "err", err)
				return
			}
			resp.Body.Close()
		}(url)
	}
}

// ═══════════════════════════════════════════════════════════════
//  Admin Server
// ═══════════════════════════════════════════════════════════════

type AdminServer struct {
	engine   *analytics.EngineObservability
	builder  *analytics.ReportBuilderObservability
	pipeline *ingestion.Pipeline
	hub      *WSHub
	cfg      *RuntimeConfig
	webhook  *WebhookDispatcher
	mux      *http.ServeMux
	apiKey   string
}

func NewAdminServer(
	engine *analytics.EngineObservability,
	pipeline *ingestion.Pipeline,
	apiKey string,
) *AdminServer {
	cfg := DefaultRuntimeConfig()
	s := &AdminServer{
		engine:   engine,
		builder:  analytics.NewReportBuilderObservability(engine),
		pipeline: pipeline,
		hub:      NewWSHub(),
		cfg:      cfg,
		webhook:  NewWebhookDispatcher(cfg),
		mux:      http.NewServeMux(),
		apiKey:   apiKey,
	}
	s.registerRoutes()
	return s
}

func (s *AdminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *AdminServer) registerRoutes() {
	// Auth-protected admin routes
	auth := s.authMiddleware

	// ── Dashboard & Reports ──────────────────────────────
	s.mux.HandleFunc("GET /admin/reports", auth(s.handleAllReports))
	s.mux.HandleFunc("GET /admin/reports/{category}", auth(s.handleReportsByCategory))
	s.mux.HandleFunc("GET /admin/reports/export/csv", auth(s.handleExportCSV))
	s.mux.HandleFunc("GET /admin/reports/export/json", auth(s.handleExportJSON))

	// ── Analytics Endpoints ─────────────────────────────
	s.mux.HandleFunc("GET /admin/analytics/executive", auth(s.handleExecutiveSummary))
	s.mux.HandleFunc("GET /admin/analytics/performance-audit", auth(s.handlePerformanceAudit))
	s.mux.HandleFunc("GET /admin/analytics/platform-health", auth(s.handlePlatformHealth))
	s.mux.HandleFunc("GET /admin/analytics/fraud", auth(s.handleFraudReport))
	s.mux.HandleFunc("GET /admin/analytics/leakage", auth(s.handleLeakageReport))
	s.mux.HandleFunc("GET /admin/analytics/churn", auth(s.handleChurnReport))
	s.mux.HandleFunc("GET /admin/analytics/surge", auth(s.handleSurgeReport))
	s.mux.HandleFunc("GET /admin/analytics/sla", auth(s.handleSLAReport))
	s.mux.HandleFunc("GET /admin/analytics/forecast", auth(s.handleForecastReport))
	s.mux.HandleFunc("GET /admin/analytics/anomalies", auth(s.handleAnomalies))
	s.mux.HandleFunc("GET /admin/analytics/correlation", auth(s.handleCorrelation))
	s.mux.HandleFunc("GET /admin/analytics/cohort", auth(s.handleCohort))
	s.mux.HandleFunc("GET /admin/analytics/geo", auth(s.handleGeoHeatmap))
	s.mux.HandleFunc("GET /admin/analytics/kpi", auth(s.handleKPILive))
	s.mux.HandleFunc("GET /admin/analytics/risk-matrix", auth(s.handleRiskMatrix))
	s.mux.HandleFunc("GET /admin/analytics/driver-risk", auth(s.handleDriverRisk))

	// ── Observability ───────────────────────────────────
	s.mux.HandleFunc("GET /admin/observability/errors", auth(s.handleErrors))
	s.mux.HandleFunc("GET /admin/observability/services", auth(s.handleServiceHealth))
	s.mux.HandleFunc("GET /admin/observability/dependencies", auth(s.handleDependencies))
	s.mux.HandleFunc("GET /admin/observability/slow-queries", auth(s.handleSlowQueries))
	s.mux.HandleFunc("GET /admin/observability/infra", auth(s.handleInfraEvents))
	s.mux.HandleFunc("GET /admin/observability/alerts", auth(s.handleAlerts))
	s.mux.HandleFunc("GET /admin/observability/deployments", auth(s.handleDeployments))
	s.mux.HandleFunc("GET /admin/observability/audit-log", auth(s.handleAuditLog))

	// ── Config ──────────────────────────────────────────
	s.mux.HandleFunc("GET /admin/config", auth(s.handleGetConfig))
	s.mux.HandleFunc("PUT /admin/config", auth(s.handleUpdateConfig))

	// ── Event Ingest ────────────────────────────────────
	s.mux.HandleFunc("POST /admin/events/ingest", auth(s.handleIngest))
	s.mux.HandleFunc("POST /admin/events/ingest/batch", auth(s.handleIngestBatch))

	// ── WebSocket ───────────────────────────────────────
	s.mux.HandleFunc("GET /admin/ws", s.handleWebSocket)

	// ── Health ──────────────────────────────────────────
	s.mux.HandleFunc("GET /admin/health", s.handleHealth)
	s.mux.HandleFunc("GET /admin/metrics/ingestion", auth(s.handleIngestionMetrics))
}

// ─────────────────────────────────────────────
//  Auth Middleware
// ─────────────────────────────────────────────

func (s *AdminServer) authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// API-key auth via header or query param
		key := r.Header.Get("X-Admin-API-Key")
		if key == "" {
			key = r.URL.Query().Get("api_key")
		}
		// Bearer token support
		if key == "" {
			auth := r.Header.Get("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				key = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if key != s.apiKey {
			jsonErr(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// ─────────────────────────────────────────────
//  Report Handlers
// ─────────────────────────────────────────────

func (s *AdminServer) handleAllReports(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.builder.BuildAll())
}

func (s *AdminServer) handleReportsByCategory(w http.ResponseWriter, r *http.Request) {
	cat := r.PathValue("category")
	all := s.builder.BuildAll()
	out := make([]analytics.ReportCard, 0)
	for _, c := range all {
		if c.Category == cat {
			out = append(out, c)
		}
	}
	jsonOK(w, out)
}

func (s *AdminServer) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	all := s.builder.BuildAll()
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=report_%s_%s.csv", category, time.Now().Format("20060102_150405")))
	cw := csv.NewWriter(w)
	for _, card := range all {
		if category != "" && card.Category != category {
			continue
		}
		for _, tbl := range card.Tables {
			_ = cw.Write([]string{"# " + card.Title + " — " + tbl.Title})
			_ = cw.Write(tbl.Headers)
			for _, row := range tbl.Rows {
				_ = cw.Write(row)
			}
			_ = cw.Write(nil)
		}
	}
	cw.Flush()
}

func (s *AdminServer) handleExportJSON(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	all := s.builder.BuildAll()
	out := all
	if category != "" {
		out = make([]analytics.ReportCard, 0)
		for _, c := range all {
			if c.Category == category {
				out = append(out, c)
			}
		}
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=report_%s_%s.json", category, time.Now().Format("20060102_150405")))
	jsonOK(w, out)
}

// ─────────────────────────────────────────────
//  Analytics Handlers
// ─────────────────────────────────────────────

func (s *AdminServer) handleExecutiveSummary(w http.ResponseWriter, r *http.Request) {
	all := s.builder.BuildAll()
	for _, c := range all {
		if c.ID == "executive-summary" {
			jsonOK(w, c)
			return
		}
	}
	jsonOK(w, map[string]string{"status": "no data yet"})
}

func (s *AdminServer) handlePerformanceAudit(w http.ResponseWriter, r *http.Request) {
	all := s.builder.BuildAll()
	for _, c := range all {
		if c.ID == "performance-audit" {
			jsonOK(w, c)
			return
		}
	}
	jsonOK(w, map[string]string{"status": "no data yet"})
}

func (s *AdminServer) handlePlatformHealth(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.engine.Observability.PlatformHealthSummary())
}

func (s *AdminServer) handleFraudReport(w http.ResponseWriter, r *http.Request) {
	minScore := 0.0
	cases := s.engine.Fraud.RecentCases(200, minScore)
	breakdown := s.engine.Fraud.SignalBreakdown()
	jsonOK(w, map[string]interface{}{
		"cases":     cases,
		"breakdown": breakdown,
		"total":     len(cases),
	})
}

func (s *AdminServer) handleLeakageReport(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]interface{}{
		"total_leakage": s.engine.Leakage.TotalLeakage(),
		"by_category":   s.engine.Leakage.TotalLeakedByCategory,
		"top_events":    s.engine.Leakage.TopLeakageOrders(50),
	})
}

func (s *AdminServer) handleChurnReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	jsonOK(w, map[string]interface{}{
		"summary":         s.engine.Churn.Summary(now),
		"at_risk_drivers": s.engine.Churn.AtRisk(now, 0.3, "driver"),
		"at_risk_users":   s.engine.Churn.AtRisk(now, 0.3, "user"),
	})
}

func (s *AdminServer) handleSurgeReport(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]interface{}{
		"top_zones": s.engine.Surge.TopSurgeZones(20),
		"stats":     s.engine.Surge.Stats(),
	})
}

func (s *AdminServer) handleSLAReport(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]interface{}{
		"services": s.engine.SLA.Snapshot(),
		"breaches": s.engine.SLA.BreachReport(0),
	})
}

func (s *AdminServer) handleForecastReport(w http.ResponseWriter, r *http.Request) {
	pts, lo, hi := s.engine.Forecast.GlobalForecast(24)
	jsonOK(w, map[string]interface{}{
		"global_24h_forecast": pts,
		"lower_bound":         lo,
		"upper_bound":         hi,
		"volatile_series":     s.engine.Forecast.TopVolatileSeries(10),
	})
}

func (s *AdminServer) handleAnomalies(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]interface{}{
		"recent":  s.engine.Anomaly.RecentAnomalies(100),
		"metrics": s.engine.Anomaly.SeriesSnapshot(),
	})
}

func (s *AdminServer) handleCorrelation(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	jsonOK(w, map[string]interface{}{
		"matrix": s.engine.Correlation.CorrelationMatrix(now),
		"chains": s.engine.Correlation.TopCausalChains(5),
	})
}

func (s *AdminServer) handleCohort(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.engine.Cohort.Matrix(12))
}

func (s *AdminServer) handleGeoHeatmap(w http.ResponseWriter, r *http.Request) {
	s.engine.GeoCluster.Recompute(50)
	gs := s.engine.GeoCluster.Stats()
	gs.RLock()
	defer gs.RUnlock()
	jsonOK(w, map[string]interface{}{
		"top_pickup":  gs.TopPickupCells,
		"top_dropoff": gs.TopDropoffCells,
		"top_density": gs.TopDensityCells,
		"total_cells": len(gs.Cells),
	})
}

func (s *AdminServer) handleKPILive(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	if window == "" {
		window = "5m"
	}
	now := time.Now()
	jsonOK(w, s.engine.KPIStream.LiveDashboard(window, now))
}

func (s *AdminServer) handleRiskMatrix(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.engine.OperationalRiskMatrix(time.Now()))
}

func (s *AdminServer) handleDriverRisk(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.engine.DriverRiskReport(50))
}

// ─────────────────────────────────────────────
//  Observability Handlers
// ─────────────────────────────────────────────

func (s *AdminServer) handleErrors(w http.ResponseWriter, r *http.Request) {
	svcFilter := r.URL.Query().Get("service")
	jsonOK(w, map[string]interface{}{
		"top_errors":   s.engine.Observability.TopErrors(50, svcFilter),
		"fast_growing": s.engine.Observability.FastGrowingErrors(20),
	})
}

func (s *AdminServer) handleServiceHealth(w http.ResponseWriter, r *http.Request) {
	obs := s.engine.Observability
	obs.Lock()
	svcs := make([]*analytics.ServiceHealth, 0, len(obs.Services))
	for _, sv := range obs.Services {
		svcs = append(svcs, sv)
	}
	obs.Unlock()
	jsonOK(w, map[string]interface{}{
		"services": svcs,
		"summary":  obs.PlatformHealthSummary(),
	})
}

func (s *AdminServer) handleDependencies(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.engine.Observability.DependencyGraph())
}

func (s *AdminServer) handleSlowQueries(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, s.engine.Observability.TopSlowQueries(50))
}

func (s *AdminServer) handleInfraEvents(w http.ResponseWriter, r *http.Request) {
	obs := s.engine.Observability
	obs.Lock()
	events := make([]analytics.InfraEvent, len(obs.InfraEvents))
	copy(events, obs.InfraEvents)
	obs.Unlock()
	jsonOK(w, events)
}

func (s *AdminServer) handleAlerts(w http.ResponseWriter, r *http.Request) {
	obs := s.engine.Observability
	obs.Lock()
	active := make(map[string]*analytics.AlertRecord)
	for k, v := range obs.ActiveAlerts {
		active[k] = v
	}
	history := make([]analytics.AlertRecord, len(obs.AlertHistory))
	copy(history, obs.AlertHistory)
	mttr := make(map[string]*analytics.AlertMTTR)
	for k, v := range obs.AlertMTTRs {
		mttr[k] = v
	}
	obs.Unlock()
	jsonOK(w, map[string]interface{}{
		"active":  active,
		"history": history,
		"mttr":    mttr,
	})
}

func (s *AdminServer) handleDeployments(w http.ResponseWriter, r *http.Request) {
	obs := s.engine.Observability
	obs.Lock()
	deploys := make([]analytics.DeploymentRecord, len(obs.Deployments))
	copy(deploys, obs.Deployments)
	obs.Unlock()
	jsonOK(w, deploys)
}

func (s *AdminServer) handleAuditLog(w http.ResponseWriter, r *http.Request) {
	obs := s.engine.Observability
	obs.Lock()
	log := make([]analytics.AdminAuditEntry, len(obs.AuditLog))
	copy(log, obs.AuditLog)
	obs.Unlock()
	jsonOK(w, log)
}

// ─────────────────────────────────────────────
//  Config Handlers
// ─────────────────────────────────────────────

func (s *AdminServer) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	s.cfg.mu.RLock()
	defer s.cfg.mu.RUnlock()
	jsonOK(w, s.cfg)
}

func (s *AdminServer) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var newCfg RuntimeConfig
	if err := json.NewDecoder(r.Body).Decode(&newCfg); err != nil {
		jsonErr(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	s.cfg.mu.Lock()
	s.cfg.FraudMinScore = newCfg.FraudMinScore
	s.cfg.VelocityMaxOrders = newCfg.VelocityMaxOrders
	s.cfg.CommissionRate = newCfg.CommissionRate
	s.cfg.CancelRateWarnPct = newCfg.CancelRateWarnPct
	s.cfg.CancelRateCritPct = newCfg.CancelRateCritPct
	s.cfg.DebtWarnThreshold = newCfg.DebtWarnThreshold
	s.cfg.WebhookURLs = newCfg.WebhookURLs
	s.cfg.FraudAutoBlock = newCfg.FraudAutoBlock
	s.cfg.mu.Unlock()
	slog.Info("admin config updated")
	jsonOK(w, map[string]string{"status": "updated"})
}

// ─────────────────────────────────────────────
//  Ingest Handlers
// ─────────────────────────────────────────────

func (s *AdminServer) handleIngest(w http.ResponseWriter, r *http.Request) {
	body := readBody(r)
	if err := s.pipeline.Ingest(r.Context(), body); err != nil {
		jsonErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *AdminServer) handleIngestBatch(w http.ResponseWriter, r *http.Request) {
	var events []json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&events); err != nil {
		jsonErr(w, "invalid batch: "+err.Error(), http.StatusBadRequest)
		return
	}
	success, failed := 0, 0
	for _, ev := range events {
		if err := s.pipeline.Ingest(r.Context(), ev); err != nil {
			failed++
		} else {
			success++
		}
	}
	jsonOK(w, map[string]interface{}{"success": success, "failed": failed})
}

// ─────────────────────────────────────────────
//  WebSocket Handler (SSE fallback for simplicity)
// ─────────────────────────────────────────────

// handleWebSocket implements SSE (Server-Sent Events) as a WS alternative
// Replace with gorilla/websocket for full WS support
func (s *AdminServer) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	clientID := r.URL.Query().Get("client_id")
	if clientID == "" {
		clientID = fmt.Sprintf("client-%d", time.Now().UnixNano())
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	flusher, ok := w.(http.Flusher)
	if !ok {
		jsonErr(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	client := s.hub.Register(clientID)
	defer s.hub.Unregister(clientID)

	// Send initial health snapshot
	snap := s.engine.Observability.PlatformHealthSummary()
	data, _ := json.Marshal(map[string]interface{}{"type": "health_snapshot", "data": snap})
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case msg := <-client.SendCh:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-ticker.C:
			// Periodic KPI push
			kpis := s.engine.KPIStream.LiveDashboard("1m", time.Now())
			kpiData, _ := json.Marshal(map[string]interface{}{"type": "kpi_update", "data": kpis})
			fmt.Fprintf(w, "data: %s\n\n", kpiData)
			flusher.Flush()
		case <-client.Done:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// ─────────────────────────────────────────────
//  System Handlers
// ─────────────────────────────────────────────

func (s *AdminServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	summary := s.engine.Observability.PlatformHealthSummary()
	status := "ok"
	if summary.CriticalAlerts > 0 || summary.UnhealthyServices > 2 {
		status = "degraded"
	}
	jsonOK(w, map[string]interface{}{
		"status":          status,
		"platform_health": summary,
		"time":            time.Now(),
	})
}

func (s *AdminServer) handleIngestionMetrics(w http.ResponseWriter, r *http.Request) {
	m := s.pipeline.Metrics()
	m.Lock()
	defer m.Unlock()
	jsonOK(w, map[string]interface{}{
		"total_received": m.TotalReceived,
		"total_parsed":   m.TotalParsed,
		"total_failed":   m.TotalFailed,
		"by_source":      m.BySource,
	})
}

// ─────────────────────────────────────────────
//  Helpers
// ─────────────────────────────────────────────

func jsonOK(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func readBody(r *http.Request) []byte {
	buf := make([]byte, 0, 8192)
	tmp := make([]byte, 8192)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return buf
}
