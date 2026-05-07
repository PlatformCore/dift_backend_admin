package metrics

import (
	"encoding/json"
	"net/http"
	"time"

	engmetrics "github.com/PlatformCore/libpackage/observability/metrics"
)

type BusinessMetrics struct{ reg *engmetrics.SimpleRegistry }

func NewBusinessMetrics() *BusinessMetrics {
	return &BusinessMetrics{reg: engmetrics.NewSimpleRegistry()}
}

var Default = NewBusinessMetrics()

func (m *BusinessMetrics) RecordIngest(latency time.Duration) {
	if m == nil || m.reg == nil {
		return
	}
	m.reg.Inc("analytics.ingest.total")
	m.reg.Observe("analytics.ingest.latency_ms", float64(latency.Milliseconds()))
}
func (m *BusinessMetrics) RecordIngestError(code string) {
	if m == nil || m.reg == nil {
		return
	}
	if code == "" {
		code = "unknown"
	}
	m.reg.Inc("analytics.ingest.errors")
	m.reg.Inc("analytics.ingest.error." + code)
}
func (m *BusinessMetrics) RecordReport(category string, latency time.Duration) {
	if m == nil || m.reg == nil {
		return
	}
	if category == "" {
		category = "all"
	}
	m.reg.Inc("analytics.report.total")
	m.reg.Inc("analytics.report.category." + category)
	m.reg.Observe("analytics.report.latency_ms", float64(latency.Milliseconds()))
}
func (m *BusinessMetrics) Snapshot() engmetrics.SimpleSnapshot {
	if m == nil || m.reg == nil {
		return engmetrics.SimpleSnapshot{}
	}
	return m.reg.Snapshot()
}
func (m *BusinessMetrics) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(m.Snapshot())
	}
}
