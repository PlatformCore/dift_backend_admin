package domain

// observability.go — event contracts for monitoring/observability sources
// Sources: log aggregator, metrics (Prometheus-style), tracing (OTLP/Jaeger),
//          error tracker (Sentry-style), APM, infra events

// ─────────────────────────────────────────────
//  Additional EventSource constants
// ─────────────────────────────────────────────

const (
	SourceLogAggregator EventSource = "log_aggregator"  // Loki / Fluentd / CloudWatch Logs
	SourceMetrics       EventSource = "metrics_service" // Prometheus / VictoriaMetrics
	SourceTracing       EventSource = "tracing_service" // Jaeger / Zipkin / OTEL
	SourceErrorTracker  EventSource = "error_tracker"   // Sentry / Rollbar / Bugsnag
	SourceAPM           EventSource = "apm_service"     // Datadog APM / NewRelic / Dynatrace
	SourceInfra         EventSource = "infra_service"   // K8s events / host metrics
	SourceAlertManager  EventSource = "alert_manager"   // PagerDuty / OpsGenie / AlertManager
	SourceAdminService  EventSource = "admin_service"   // internal admin backend
)

// ─────────────────────────────────────────────
//  Additional EventType constants
// ─────────────────────────────────────────────

const (
	// Logs
	EvtLogError EventType = "log.error"
	EvtLogWarn  EventType = "log.warn"
	EvtLogInfo  EventType = "log.info"
	EvtLogFatal EventType = "log.fatal"

	// Metrics
	EvtMetricGauge     EventType = "metric.gauge"
	EvtMetricCounter   EventType = "metric.counter"
	EvtMetricHistogram EventType = "metric.histogram"
	EvtMetricSummary   EventType = "metric.summary"

	// Tracing
	EvtSpanStarted  EventType = "span.started"
	EvtSpanFinished EventType = "span.finished"
	EvtSpanError    EventType = "span.error"

	// Error tracker
	EvtErrorOccurred  EventType = "error.occurred"
	EvtErrorResolved  EventType = "error.resolved"
	EvtErrorRegressed EventType = "error.regressed"

	// APM
	EvtAPMTransaction  EventType = "apm.transaction"
	EvtAPMProfileFlame EventType = "apm.profile_flame"
	EvtAPMSlowQuery    EventType = "apm.slow_query"

	// Infra
	EvtInfraPodRestart   EventType = "infra.pod_restart"
	EvtInfraNodePressure EventType = "infra.node_pressure"
	EvtInfraScaleEvent   EventType = "infra.scale_event"
	EvtInfraDeployment   EventType = "infra.deployment"
	EvtInfraDiskPressure EventType = "infra.disk_pressure"
	EvtInfraOOM          EventType = "infra.oom_killed"

	// Alerts
	EvtAlertFired    EventType = "alert.fired"
	EvtAlertResolved EventType = "alert.resolved"
	EvtAlertSilenced EventType = "alert.silenced"

	// Admin
	EvtAdminLogin        EventType = "admin.login"
	EvtAdminConfigChange EventType = "admin.config_changed"
	EvtAdminUserAction   EventType = "admin.user_action"
	EvtAdminReportExport EventType = "admin.report_exported"
	EvtAdminAudit        EventType = "admin.audit_log"
)

// ─────────────────────────────────────────────
//  Observability Payloads
// ─────────────────────────────────────────────

type LogPayload struct {
	Level      string            `json:"level"` // error | warn | info | fatal
	Service    string            `json:"service"`
	Message    string            `json:"message"`
	StackTrace string            `json:"stack_trace,omitempty"`
	TraceID    string            `json:"trace_id,omitempty"`
	SpanID     string            `json:"span_id,omitempty"`
	UserID     string            `json:"user_id,omitempty"`
	RequestID  string            `json:"request_id,omitempty"`
	HTTPStatus int               `json:"http_status,omitempty"`
	DurationMs float64           `json:"duration_ms,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

type MetricPayload struct {
	Name       string            `json:"name"`        // e.g. "http_request_duration_seconds"
	MetricType string            `json:"metric_type"` // gauge | counter | histogram | summary
	Value      float64           `json:"value"`
	Labels     map[string]string `json:"labels"`
	// For histogram/summary
	Buckets     map[string]uint64  `json:"buckets,omitempty"`   // "0.1" → count
	Quantiles   map[string]float64 `json:"quantiles,omitempty"` // "0.99" → value
	SampleCount uint64             `json:"sample_count,omitempty"`
	SampleSum   float64            `json:"sample_sum,omitempty"`
}

type SpanPayload struct {
	TraceID       string            `json:"trace_id"`
	SpanID        string            `json:"span_id"`
	ParentSpanID  string            `json:"parent_span_id,omitempty"`
	OperationName string            `json:"operation_name"`
	ServiceName   string            `json:"service_name"`
	StartTimeMs   int64             `json:"start_time_ms"`
	DurationMs    float64           `json:"duration_ms"`
	StatusCode    int               `json:"status_code"` // OTLP: 0=unset, 1=ok, 2=error
	Tags          map[string]string `json:"tags,omitempty"`
	Logs          []SpanLog         `json:"logs,omitempty"`
	HasError      bool              `json:"has_error"`
}

type SpanLog struct {
	TimeMs int64             `json:"time_ms"`
	Fields map[string]string `json:"fields"`
}

type ErrorPayload struct {
	ErrorID        string            `json:"error_id"`
	Fingerprint    string            `json:"fingerprint"` // deduplication hash
	Type           string            `json:"type"`        // e.g. "NullPointerException"
	Message        string            `json:"message"`
	StackTrace     string            `json:"stack_trace"`
	Service        string            `json:"service"`
	Environment    string            `json:"environment"` // prod | staging | dev
	Level          string            `json:"level"`       // fatal | error | warning
	Count          int64             `json:"count"`       // occurrences since last seen
	UserID         string            `json:"user_id,omitempty"`
	URL            string            `json:"url,omitempty"`
	ReleaseVersion string            `json:"release_version,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
	FirstSeen      int64             `json:"first_seen_ms"`
	LastSeen       int64             `json:"last_seen_ms"`
}

type APMTransactionPayload struct {
	TransactionID string  `json:"transaction_id"`
	Name          string  `json:"name"` // e.g. "GET /api/v1/orders"
	Type          string  `json:"type"` // request | scheduled | background
	Service       string  `json:"service"`
	DurationMs    float64 `json:"duration_ms"`
	Result        string  `json:"result"` // success | failure | timeout
	HTTPMethod    string  `json:"http_method,omitempty"`
	HTTPStatus    int     `json:"http_status,omitempty"`
	SpanCount     int     `json:"span_count"`
	ErrorCount    int     `json:"error_count"`
	// DB stats
	DBQueryCount int     `json:"db_query_count,omitempty"`
	DBDurationMs float64 `json:"db_duration_ms,omitempty"`
	SlowQuerySQL string  `json:"slow_query_sql,omitempty"`
}

type InfraPayload struct {
	NodeName      string  `json:"node_name,omitempty"`
	PodName       string  `json:"pod_name,omitempty"`
	Namespace     string  `json:"namespace,omitempty"`
	Service       string  `json:"service"`
	EventKind     string  `json:"event_kind"` // matches EvtInfra* constants
	Reason        string  `json:"reason,omitempty"`
	RestartCount  int     `json:"restart_count,omitempty"`
	CPUPercent    float64 `json:"cpu_percent,omitempty"`
	MemoryPercent float64 `json:"memory_percent,omitempty"`
	DiskPercent   float64 `json:"disk_percent,omitempty"`
	// Scale events
	ReplicasBefore int `json:"replicas_before,omitempty"`
	ReplicasAfter  int `json:"replicas_after,omitempty"`
	// Deployment
	ImageTag   string `json:"image_tag,omitempty"`
	DeployedBy string `json:"deployed_by,omitempty"`
}

type AlertPayload struct {
	AlertName   string            `json:"alert_name"`
	Severity    string            `json:"severity"` // critical | warning | info
	Service     string            `json:"service"`
	Description string            `json:"description"`
	RunbookURL  string            `json:"runbook_url,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	ValueAtFire float64           `json:"value_at_fire,omitempty"`
	Threshold   float64           `json:"threshold,omitempty"`
	Duration    string            `json:"duration,omitempty"` // "5m"
}

type AdminPayload struct {
	AdminID    string            `json:"admin_id"`
	AdminEmail string            `json:"admin_email"`
	Action     string            `json:"action"`
	TargetType string            `json:"target_type,omitempty"` // user | driver | order | config
	TargetID   string            `json:"target_id,omitempty"`
	OldValue   string            `json:"old_value,omitempty"`
	NewValue   string            `json:"new_value,omitempty"`
	IPAddress  string            `json:"ip_address,omitempty"`
	UserAgent  string            `json:"user_agent,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}
