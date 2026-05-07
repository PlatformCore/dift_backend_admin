// Package metrics provides a centralised Prometheus metrics registry for the
// observability-control-service. All subsystems register their instruments here
// so they appear under a consistent namespace and can be scraped from one endpoint.
package metrics

import (
	"fmt"
	"net/http"

	"github.com/observability-control/internal/config"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

// Registry wraps a Prometheus registry and exposes pre-built instruments for
// every subsystem in the service.
type Registry struct {
	reg *prometheus.Registry
	log *zap.Logger
	cfg config.MetricsConfig

	// ── Collector pipeline ──────────────────────────────────────
	LogsIngested     *prometheus.CounterVec
	LogsDropped      *prometheus.CounterVec
	LogBytesIngested *prometheus.CounterVec

	MetricsScrapeTotal   *prometheus.CounterVec
	MetricsScrapeErrors  *prometheus.CounterVec
	MetricsScrapeLatency *prometheus.HistogramVec

	SpansReceived *prometheus.CounterVec
	SpansDropped  *prometheus.CounterVec
	SpanLatency   *prometheus.HistogramVec

	// ── Exporter ────────────────────────────────────────────────
	ExportBatchTotal   *prometheus.CounterVec
	ExportBatchErrors  *prometheus.CounterVec
	ExportBatchLatency *prometheus.HistogramVec
	ExportQueueDepth   *prometheus.GaugeVec

	// ── Alert engine ────────────────────────────────────────────
	AlertsFired          *prometheus.CounterVec
	AlertsResolved       *prometheus.CounterVec
	AlertNotifTotal      *prometheus.CounterVec
	AlertNotifErrors     *prometheus.CounterVec
	AlertRuleEvalTotal   *prometheus.CounterVec
	AlertRuleEvalLatency *prometheus.HistogramVec
	ActiveAlerts         *prometheus.GaugeVec

	// ── HTTP server ─────────────────────────────────────────────
	HTTPRequestsTotal   *prometheus.CounterVec
	HTTPRequestDuration *prometheus.HistogramVec
	HTTPActiveRequests  prometheus.Gauge

	// ── gRPC server ─────────────────────────────────────────────
	GRPCRequestsTotal   *prometheus.CounterVec
	GRPCRequestDuration *prometheus.HistogramVec

	// ── Runtime ─────────────────────────────────────────────────
	// (Go runtime metrics collected automatically via collectors.NewGoCollector)
}

var defaultLatencyBuckets = []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}
var defaultSizeBuckets = []float64{64, 256, 1024, 4096, 16384, 65536, 262144, 1048576}

// NewRegistry creates and registers all metrics.
func NewRegistry(cfg config.MetricsConfig, log *zap.Logger) *Registry {
	reg := prometheus.NewRegistry()

	// Standard Go runtime + process metrics
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	ns := cfg.Namespace
	if ns == "" {
		ns = "ocs"
	}

	r := &Registry{reg: reg, log: log, cfg: cfg}
	r.registerAll(ns)

	return r
}

func (r *Registry) registerAll(ns string) {
	must := func(c prometheus.Collector) prometheus.Collector {
		r.reg.MustRegister(c)
		return c
	}

	counter := func(name, help string, labels ...string) *prometheus.CounterVec {
		c := prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: ns,
			Name:      name,
			Help:      help,
		}, labels)
		must(c)
		return c
	}

	histogram := func(name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
		h := prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: ns,
			Name:      name,
			Help:      help,
			Buckets:   buckets,
		}, labels)
		must(h)
		return h
	}

	gauge := func(name, help string, labels ...string) *prometheus.GaugeVec {
		g := prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: ns,
			Name:      name,
			Help:      help,
		}, labels)
		must(g)
		return g
	}

	// ── Collector ────────────────────────────────────────────────
	r.LogsIngested = counter("logs_ingested_total", "Total log entries ingested.", "source", "tenant", "level")
	r.LogsDropped = counter("logs_dropped_total", "Total log entries dropped.", "reason", "tenant")
	r.LogBytesIngested = counter("log_bytes_ingested_total", "Total bytes of log data ingested.", "source", "tenant")

	r.MetricsScrapeTotal = counter("metrics_scrape_total", "Total Prometheus scrape attempts.", "target")
	r.MetricsScrapeErrors = counter("metrics_scrape_errors_total", "Total failed scrape attempts.", "target", "reason")
	r.MetricsScrapeLatency = histogram("metrics_scrape_duration_seconds", "Scrape latency.", defaultLatencyBuckets, "target")

	r.SpansReceived = counter("spans_received_total", "Total trace spans received.", "service", "tenant")
	r.SpansDropped = counter("spans_dropped_total", "Total spans dropped.", "reason")
	r.SpanLatency = histogram("span_duration_seconds", "Span duration distribution.", defaultLatencyBuckets, "service", "operation")

	// ── Exporter ─────────────────────────────────────────────────
	r.ExportBatchTotal = counter("export_batch_total", "Total export batches sent.", "exporter", "tenant")
	r.ExportBatchErrors = counter("export_batch_errors_total", "Total failed export batches.", "exporter", "reason")
	r.ExportBatchLatency = histogram("export_batch_duration_seconds", "Export batch send latency.", defaultLatencyBuckets, "exporter")
	r.ExportQueueDepth = gauge("export_queue_depth", "Current depth of the export queue.", "exporter")

	// ── Alert engine ─────────────────────────────────────────────
	r.AlertsFired = counter("alerts_fired_total", "Total alerts fired.", "alertname", "severity", "tenant")
	r.AlertsResolved = counter("alerts_resolved_total", "Total alerts resolved.", "alertname", "severity", "tenant")
	r.AlertNotifTotal = counter("alert_notifications_total", "Total alert notifications sent.", "channel", "status")
	r.AlertNotifErrors = counter("alert_notification_errors_total", "Total failed notifications.", "channel", "reason")
	r.AlertRuleEvalTotal = counter("alert_rule_evaluations_total", "Total rule evaluation cycles.", "rule_group")
	r.AlertRuleEvalLatency = histogram("alert_rule_evaluation_duration_seconds", "Rule evaluation latency.", defaultLatencyBuckets, "rule_group")
	r.ActiveAlerts = gauge("active_alerts", "Currently firing alerts.", "alertname", "severity", "tenant")

	// ── HTTP ─────────────────────────────────────────────────────
	r.HTTPRequestsTotal = counter("http_requests_total", "Total HTTP requests.", "method", "path", "status_code", "tenant")
	r.HTTPRequestDuration = histogram("http_request_duration_seconds", "HTTP request latency.", defaultLatencyBuckets, "method", "path")
	r.HTTPActiveRequests = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: ns,
		Name:      "http_active_requests",
		Help:      "Number of in-flight HTTP requests.",
	})
	r.reg.MustRegister(r.HTTPActiveRequests)

	// ── gRPC ─────────────────────────────────────────────────────
	r.GRPCRequestsTotal = counter("grpc_requests_total", "Total gRPC requests.", "method", "code")
	r.GRPCRequestDuration = histogram("grpc_request_duration_seconds", "gRPC request latency.", defaultLatencyBuckets, "method")

	fmt.Println("[metrics] all instruments registered")
}

// Handler returns the Prometheus HTTP handler.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
}

// Gatherer returns the underlying gatherer (for push gateway use).
func (r *Registry) Gatherer() prometheus.Gatherer {
	return r.reg
}

// Registerer returns the underlying registerer.
func (r *Registry) Registerer() prometheus.Registerer {
	return r.reg
}
