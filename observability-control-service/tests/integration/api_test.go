//go:build integration

// Package integration tests the full HTTP API stack without external dependencies.
// Run with: go test -tags=integration ./tests/integration/...
package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/observability-control/internal/adapter/inbound/http/router"
	"github.com/observability-control/internal/alert"
	"github.com/observability-control/internal/collector"
	"github.com/observability-control/internal/config"
	"github.com/observability-control/internal/metrics"
	"go.uber.org/zap"
)

func buildTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	log, _ := zap.NewDevelopment()
	cfg := &config.Config{
		Env:     "test",
		Version: "0.0.0-test",
		Server:  config.ServerConfig{Addr: ":0"},
		Metrics: config.MetricsConfig{Enabled: true, Path: "/metrics", Namespace: "ocs_test"},
		Auth:    config.AuthConfig{Enabled: false},
		MultiTenant: config.MultiTenantConfig{
			Enabled:       true,
			DefaultTenant: "default",
			HeaderName:    "X-Tenant-ID",
		},
		Alert: config.AlertConfig{
			Enabled:            false,
			EvaluationInterval: time.Second,
			Deduplication:      config.DedupConfig{Enabled: true, Window: time.Minute},
			Grouping:           config.GroupingConfig{Enabled: false},
		},
		Collector: config.CollectorConfig{
			BufferSize:    100,
			FlushInterval: time.Second,
			LogIngestion:  config.LogIngestionConfig{MaxBatchSize: 100},
		},
	}

	reg := metrics.NewRegistry(cfg.Metrics, log)

	col, err := collector.New(cfg.Collector, reg, log)
	if err != nil {
		t.Fatalf("collector: %v", err)
	}

	alertEngine, err := alert.NewEngine(cfg.Alert, log)
	if err != nil {
		t.Fatalf("alert engine: %v", err)
	}

	srv, err := router.New(router.Options{
		Config:    cfg,
		Log:       log,
		Metrics:   reg,
		Collector: col,
		Alert:     alertEngine,
	})
	if err != nil {
		t.Fatalf("router: %v", err)
	}

	return httptest.NewServer(srv.Handler)
}

// ── Health ────────────────────────────────────────────────────────────────────

func TestHealthz(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

func TestReadyz(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

// ── Log ingestion ─────────────────────────────────────────────────────────────

func TestLogIngest_Single(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	payload := collector.LogEntry{
		Timestamp: time.Now().UTC(),
		Level:     "info",
		Message:   "integration test log",
		Source:    "test",
		TenantID:  "default",
		Labels:    map[string]string{"app": "test"},
	}
	body, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/api/v1/logs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("expected 202, got %d", resp.StatusCode)
	}
}

func TestLogIngest_Batch(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	batch := make([]collector.LogEntry, 10)
	for i := range batch {
		batch[i] = collector.LogEntry{
			Timestamp: time.Now().UTC(),
			Level:     "info",
			Message:   fmt.Sprintf("batch log %d", i),
			Source:    "test",
		}
	}
	body, _ := json.Marshal(batch)
	resp, err := http.Post(ts.URL+"/api/v1/logs/batch", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("expected 202, got %d", resp.StatusCode)
	}
}

func TestLogIngest_BadJSON(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/v1/logs", "application/json",
		bytes.NewBufferString("{invalid json"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", resp.StatusCode)
	}
}

// ── Alert fire ────────────────────────────────────────────────────────────────

func TestAlertFire(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	payload := alert.Alert{
		Name:     "IntegrationTestAlert",
		Severity: alert.SeverityWarning,
		TenantID: "default",
		Labels:   map[string]string{"env": "test"},
	}
	body, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/api/v1/alerts", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("expected 202, got %d", resp.StatusCode)
	}
}

func TestAlertList(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/alerts")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

// ── Metrics ───────────────────────────────────────────────────────────────────

func TestMetricsEndpoint(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		t.Error("metrics endpoint should return Content-Type")
	}
}

// ── Trace ingest ──────────────────────────────────────────────────────────────

func TestTraceIngest(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	spans := []collector.Span{
		{
			TraceID:    "abc123",
			SpanID:     "span001",
			Name:       "GET /api/orders",
			Service:    "order-service",
			TenantID:   "default",
			StartTime:  time.Now().Add(-100 * time.Millisecond),
			EndTime:    time.Now(),
			Attributes: map[string]string{"http.method": "GET"},
		},
	}
	body, _ := json.Marshal(spans)
	resp, err := http.Post(ts.URL+"/api/v1/traces", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("expected 202, got %d", resp.StatusCode)
	}
}

// ── 404 / 405 ─────────────────────────────────────────────────────────────────

func TestNotFound(t *testing.T) {
	ts := buildTestServer(t)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}
