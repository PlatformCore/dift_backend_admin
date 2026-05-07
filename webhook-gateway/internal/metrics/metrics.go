// Package metrics provides Prometheus instrumentation for the gateway.
// Exposes: request counters, dispatch latency histograms, NATS publish stats,
// provider-level error rates, and inflight gauge.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// ── Metric declarations ───────────────────────────────────────────────────────

var (
	// HTTP layer
	HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "http_requests_total",
		Help:      "Total inbound HTTP webhook requests.",
	}, []string{"provider", "status"})

	HTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "whg",
		Name:      "http_request_duration_seconds",
		Help:      "End-to-end HTTP request latency.",
		Buckets:   prometheus.DefBuckets,
	}, []string{"provider"})

	HTTPRequestSizeBytes = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "whg",
		Name:      "http_request_size_bytes",
		Help:      "Size of inbound webhook payloads.",
		Buckets:   prometheus.ExponentialBuckets(512, 4, 8), // 512B…8MB
	}, []string{"provider"})

	HTTPInflight = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "whg",
		Name:      "http_inflight_requests",
		Help:      "Currently in-flight webhook requests.",
	}, []string{"provider"})

	// Signature verification
	VerificationTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "signature_verification_total",
		Help:      "Webhook signature verification results.",
	}, []string{"provider", "result"}) // result: "ok" | "fail"

	// Dispatch / NATS
	DispatchTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "dispatch_total",
		Help:      "Total events dispatched to NATS.",
	}, []string{"provider", "event_type", "result"}) // result: "ok" | "error"

	DispatchDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "whg",
		Name:      "dispatch_duration_seconds",
		Help:      "Latency of NATS publish calls.",
		Buckets:   []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1},
	}, []string{"provider", "subject"})

	NATSPublishBytes = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "nats_publish_bytes_total",
		Help:      "Total bytes published to NATS.",
	}, []string{"subject"})

	NATSPublishErrors = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "nats_publish_errors_total",
		Help:      "NATS publish error count.",
	}, []string{"subject"})

	// Idempotency / dedup
	IdempotencyHits = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "idempotency_hits_total",
		Help:      "Duplicate webhook deliveries rejected by idempotency layer.",
	}, []string{"provider"})

	// Rate limit
	RateLimitDropped = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: "whg",
		Name:      "rate_limit_dropped_total",
		Help:      "Requests dropped by the global rate limiter.",
	})
)

// Handler returns the Prometheus /metrics HTTP handler.
func Handler() http.Handler {
	return promhttp.Handler()
}

// ── Convenience helpers used by middleware ────────────────────────────────────

// ObserveRequest records HTTP-layer metrics for one completed request.
func ObserveRequest(provider string, statusCode int, duration time.Duration, bodyBytes int64) {
	status := strconv.Itoa(statusCode)
	HTTPRequestsTotal.WithLabelValues(provider, status).Inc()
	HTTPRequestDuration.WithLabelValues(provider).Observe(duration.Seconds())
	HTTPRequestSizeBytes.WithLabelValues(provider).Observe(float64(bodyBytes))
}

// ObserveVerification records a signature check result.
func ObserveVerification(provider string, ok bool) {
	result := "ok"
	if !ok {
		result = "fail"
	}
	VerificationTotal.WithLabelValues(provider, result).Inc()
}

// ObserveDispatch records a NATS publish result with latency.
func ObserveDispatch(provider, eventType, subject string, duration time.Duration, err error) {
	result := "ok"
	if err != nil {
		result = "error"
		NATSPublishErrors.WithLabelValues(subject).Inc()
	} else {
		DispatchDuration.WithLabelValues(provider, subject).Observe(duration.Seconds())
	}
	DispatchTotal.WithLabelValues(provider, eventType, result).Inc()
}
