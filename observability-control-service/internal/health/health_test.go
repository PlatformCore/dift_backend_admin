package health_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/observability-control/internal/health"
	"go.uber.org/zap"
)

// ── Mock checker ─────────────────────────────────────────────────────────────

type mockChecker struct {
	name   string
	result health.CheckResult
}

func (m *mockChecker) Name() string { return m.name }
func (m *mockChecker) Check(_ context.Context) health.CheckResult {
	m.result.Name = m.name
	return m.result
}

// ── Registry ─────────────────────────────────────────────────────────────────

func TestRegistry_AllOK(t *testing.T) {
	log, _ := zap.NewNop().Desugar().With(), zap.NewNop()
	_ = log
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"db", health.CheckResult{Status: health.StatusOK}})
	reg.Register(&mockChecker{"redis", health.CheckResult{Status: health.StatusOK}})

	report := reg.Check(context.Background())
	if report.Status != health.StatusOK {
		t.Errorf("expected OK, got %s", report.Status)
	}
	if len(report.Checks) != 2 {
		t.Errorf("expected 2 checks, got %d", len(report.Checks))
	}
}

func TestRegistry_OneDown(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"db", health.CheckResult{Status: health.StatusOK}})
	reg.Register(&mockChecker{"kafka", health.CheckResult{Status: health.StatusDown, Message: "connection refused"}})

	report := reg.Check(context.Background())
	if report.Status != health.StatusDown {
		t.Errorf("expected Down when one checker is down, got %s", report.Status)
	}
}

func TestRegistry_OneDegraded(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"db", health.CheckResult{Status: health.StatusOK}})
	reg.Register(&mockChecker{"loki", health.CheckResult{Status: health.StatusDegraded}})

	report := reg.Check(context.Background())
	if report.Status != health.StatusDegraded {
		t.Errorf("expected Degraded, got %s", report.Status)
	}
}

func TestRegistry_DownBeatsDegraed(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"a", health.CheckResult{Status: health.StatusDegraded}})
	reg.Register(&mockChecker{"b", health.CheckResult{Status: health.StatusDown}})

	report := reg.Check(context.Background())
	if report.Status != health.StatusDown {
		t.Error("Down should override Degraded")
	}
}

// ── HTTP handlers ─────────────────────────────────────────────────────────────

func TestLivenessHandler_Returns200(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reg.LivenessHandler()(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("liveness: expected 200, got %d", w.Code)
	}
}

func TestReadinessHandler_OKWhenHealthy(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"db", health.CheckResult{Status: health.StatusOK}})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	reg.ReadinessHandler()(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("readiness: expected 200, got %d", w.Code)
	}
}

func TestReadinessHandler_503WhenDown(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"db", health.CheckResult{Status: health.StatusDown}})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	reg.ReadinessHandler()(w, r)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("readiness: expected 503, got %d", w.Code)
	}
}

func TestFullHandler_ReturnsJSON(t *testing.T) {
	reg := health.NewRegistry("1.0.0", zap.NewNop())
	reg.Register(&mockChecker{"test", health.CheckResult{Status: health.StatusOK, Message: "ok"}})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/healthz/full", nil)
	reg.FullHandler()(w, r)

	var report health.Report
	if err := json.NewDecoder(w.Body).Decode(&report); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if report.Version != "1.0.0" {
		t.Errorf("expected version 1.0.0, got %s", report.Version)
	}
}

// ── HTTPChecker ───────────────────────────────────────────────────────────────

func TestHTTPChecker_OK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	c := health.NewHTTPChecker("test-svc", ts.URL, 1000)
	result := c.Check(context.Background())
	if result.Status != health.StatusOK {
		t.Errorf("expected OK, got %s: %s", result.Status, result.Message)
	}
}

func TestHTTPChecker_Down(t *testing.T) {
	// Point at a port that's definitely not listening
	c := health.NewHTTPChecker("broken-svc", "http://127.0.0.1:19999", 1000)
	result := c.Check(context.Background())
	if result.Status != health.StatusDown {
		t.Errorf("expected Down, got %s", result.Status)
	}
}

func TestHTTPChecker_Degraded_On5xx(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	c := health.NewHTTPChecker("err-svc", ts.URL, 1000)
	result := c.Check(context.Background())
	if result.Status != health.StatusDown {
		t.Errorf("expected Down on 5xx, got %s", result.Status)
	}
}
