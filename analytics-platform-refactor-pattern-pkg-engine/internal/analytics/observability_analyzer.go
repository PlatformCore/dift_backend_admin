package analytics

// observability_analyzer.go
//
//  18. ObservabilityAnalyzer — unified ingestion of:
//        logs (error/warn/fatal), metrics (gauge/counter/histogram),
//        traces (spans, latency, error rate), error tracker events,
//        APM transactions, infra events (pod restart, OOM, scale),
//        alerts (fired/resolved)
//
//  Produces:
//    • ServiceHealthMap    — per-service error rate, P99, availability
//    • ErrorFingerprints   — grouped recurring errors with trend
//    • InfraStabilityScore — pod restarts + OOM + pressure events
//    • AlertHistory        — MTTA / MTTR per alert name
//    • SlowQueryRegistry   — top slow DB queries per service
//    • DependencyMap       — inferred service call graph from spans
//    • DeploymentImpact    — correlate deploy events with error spikes

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"analytics/internal/domain"
	"analytics/internal/ingestion"
)

// ═══════════════════════════════════════════════════════════════
//  Service Health Map
// ═══════════════════════════════════════════════════════════════

type ServiceHealth struct {
	ServiceName string
	// Error rates
	ErrorCount    int64
	WarnCount     int64
	FatalCount    int64
	TotalLogLines int64
	ErrorRatePct  float64
	// Latency (from APM / spans)
	P50Ms           float64
	P95Ms           float64
	P99Ms           float64
	totalDurSamples []float64 // reservoir, cap 2000
	// Availability (uptime proxy: 1 - (fatal+error) / total_txns)
	TotalTransactions  int64
	FailedTransactions int64
	AvailabilityPct    float64
	// Throughput
	RPMEWM        float64 // requests per minute (EWM)
	lastRPMUpdate time.Time
	rpmWindow     []time.Time // last 1-min sliding window
	// Recent anomaly markers
	HasActiveAlert bool
	LastAlertName  string
	LastAlertAt    time.Time
	// Infra
	PodRestarts int64
	OOMKills    int64
	// Score 0-100
	HealthScore int
	mu          sync.Mutex
}

func newServiceHealth(name string) *ServiceHealth {
	return &ServiceHealth{
		ServiceName:     name,
		totalDurSamples: make([]float64, 0, 2000),
	}
}

func (s *ServiceHealth) recordDuration(ms float64) {
	if len(s.totalDurSamples) < 2000 {
		s.totalDurSamples = append(s.totalDurSamples, ms)
	} else {
		// Replace random slot (reservoir sampling)
		idx := int(pseudoRandInt(int64(len(s.totalDurSamples)))) % 2000
		s.totalDurSamples[idx] = ms
	}
	if len(s.totalDurSamples) >= 10 {
		sorted := make([]float64, len(s.totalDurSamples))
		copy(sorted, s.totalDurSamples)
		sort.Float64s(sorted)
		s.P50Ms = percentile(sorted, 0.50)
		s.P95Ms = percentile(sorted, 0.95)
		s.P99Ms = percentile(sorted, 0.99)
	}
}

func (s *ServiceHealth) recomputeScore() {
	score := 100.0
	// Error rate penalty
	if s.TotalLogLines > 0 {
		errRate := float64(s.ErrorCount+s.FatalCount*3) / float64(s.TotalLogLines)
		score -= math.Min(errRate*200, 40)
	}
	// Availability penalty
	if s.AvailabilityPct < 99 {
		score -= (99 - s.AvailabilityPct) * 3
	}
	// Infra penalty
	score -= math.Min(float64(s.PodRestarts)*2, 20)
	score -= math.Min(float64(s.OOMKills)*5, 15)
	// P99 penalty: >1s costs points
	if s.P99Ms > 1000 {
		score -= math.Min((s.P99Ms-1000)/500, 15)
	}
	if s.HasActiveAlert {
		score -= 10
	}
	s.HealthScore = int(math.Max(0, math.Min(100, score)))
	if s.TotalLogLines > 0 {
		s.ErrorRatePct = float64(s.ErrorCount+s.FatalCount) / float64(s.TotalLogLines) * 100
	}
	if s.TotalTransactions > 0 {
		s.AvailabilityPct = (1 - float64(s.FailedTransactions)/float64(s.TotalTransactions)) * 100
	}
}

// ═══════════════════════════════════════════════════════════════
//  Error Fingerprint Registry
// ═══════════════════════════════════════════════════════════════

type ErrorFingerprint struct {
	Fingerprint     string
	ErrorType       string
	Message         string
	Service         string
	Environment     string
	OccurrenceCount int64
	AffectedUsers   map[string]struct{}
	FirstSeen       time.Time
	LastSeen        time.Time
	// Trend: hourly bucket → count
	HourlyTrend map[string]int64
	Resolved    bool
	// Velocity: how fast is it growing?
	VelocityPerHour float64
}

// ═══════════════════════════════════════════════════════════════
//  Alert MTTA/MTTR Tracker
// ═══════════════════════════════════════════════════════════════

type AlertRecord struct {
	AlertName  string
	Severity   string
	Service    string
	FiredAt    time.Time
	ResolvedAt time.Time
	TTASeconds float64 // time-to-acknowledge (first action)
	TTRSeconds float64 // time-to-resolve
	IsResolved bool
}

type AlertMTTR struct {
	AlertName     string
	Service       string
	TotalFired    int64
	TotalResolved int64
	AvgTTRSeconds float64
	totalTTR      float64
	P95TTRSeconds float64
	ttrSamples    []float64
}

// ═══════════════════════════════════════════════════════════════
//  Dependency Map (inferred from spans)
// ═══════════════════════════════════════════════════════════════

type ServiceEdge struct {
	From       string
	To         string
	CallCount  int64
	ErrorCount int64
	AvgLatMs   float64
	totalLatMs float64
	ErrorRate  float64
}

// ═══════════════════════════════════════════════════════════════
//  Deployment Impact Tracker
// ═══════════════════════════════════════════════════════════════

type DeploymentRecord struct {
	Service    string
	ImageTag   string
	DeployedBy string
	DeployedAt time.Time
	// Snapshot of error rate before (taken at deploy time) vs after
	ErrorRateBefore float64
	ErrorRateAfter  float64 // updated 10 min post-deploy
	Impact          string  // "improved" | "degraded" | "neutral"
}

// ═══════════════════════════════════════════════════════════════
//  18. ObservabilityAnalyzer — main struct
// ═══════════════════════════════════════════════════════════════

type ObservabilityAnalyzer struct {
	mu sync.RWMutex

	// Service health per service name
	Services map[string]*ServiceHealth

	// Error fingerprints
	Errors          map[string]*ErrorFingerprint // key = fingerprint hash
	errorsByService map[string][]string          // service → []fingerprint

	// Metrics time series: "service::metric_name" → hourly values
	MetricSeries map[string]map[string]float64 // key → hour-bucket → value

	// Spans: open spans by span_id
	openSpans map[string]*domain.SpanPayload
	// Dependency edges: "from::to" → ServiceEdge
	DependencyMap map[string]*ServiceEdge

	// Alert records
	ActiveAlerts map[string]*AlertRecord // key = alert_name::service
	AlertHistory []AlertRecord
	AlertMTTRs   map[string]*AlertMTTR

	// Deployments
	Deployments []DeploymentRecord

	// Slow queries
	SlowQueries []SlowQuery

	// Infra events
	InfraEvents []InfraEvent

	// Admin audit
	AuditLog []AdminAuditEntry

	maxHistory int
}

type SlowQuery struct {
	Service    string
	SQL        string
	DurationMs float64
	DetectedAt time.Time
	Count      int64
}

type InfraEvent struct {
	Kind      string
	Service   string
	PodName   string
	NodeName  string
	Reason    string
	OccuredAt time.Time
	Details   map[string]interface{}
}

type AdminAuditEntry struct {
	AdminID    string
	Action     string
	TargetType string
	TargetID   string
	Before     string
	After      string
	IP         string
	At         time.Time
}

func NewObservabilityAnalyzer() *ObservabilityAnalyzer {
	return &ObservabilityAnalyzer{
		Services:        make(map[string]*ServiceHealth),
		Errors:          make(map[string]*ErrorFingerprint),
		errorsByService: make(map[string][]string),
		MetricSeries:    make(map[string]map[string]float64),
		openSpans:       make(map[string]*domain.SpanPayload),
		DependencyMap:   make(map[string]*ServiceEdge),
		ActiveAlerts:    make(map[string]*AlertRecord),
		AlertMTTRs:      make(map[string]*AlertMTTR),
		maxHistory:      10_000,
	}
}

func (a *ObservabilityAnalyzer) getOrCreateService(name string) *ServiceHealth {
	if s, ok := a.Services[name]; ok {
		return s
	}
	s := newServiceHealth(name)
	a.Services[name] = s
	return s
}

// ─────────────────────────────────────────────
//  Handle — routes by source/type
// ─────────────────────────────────────────────

func (a *ObservabilityAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	switch e.Raw.Source {
	case domain.SourceLogAggregator:
		return a.handleLog(e)
	case domain.SourceMetrics:
		return a.handleMetric(e)
	case domain.SourceTracing:
		return a.handleSpan(e)
	case domain.SourceErrorTracker:
		return a.handleError(e)
	case domain.SourceAPM:
		return a.handleAPM(e)
	case domain.SourceInfra:
		return a.handleInfra(e)
	case domain.SourceAlertManager:
		return a.handleAlert(e)
	case domain.SourceAdminService:
		return a.handleAdmin(e)
	}
	return nil
}

func (a *ObservabilityAnalyzer) handleLog(e *ingestion.ParsedEvent) error {
	p, ok := e.Raw.Payload["service"]
	if !ok {
		return nil
	}
	svc := fmt.Sprintf("%v", p)
	level := fmt.Sprintf("%v", e.Raw.Payload["level"])

	sh := a.getOrCreateService(svc)
	sh.mu.Lock()
	sh.TotalLogLines++
	switch level {
	case "error":
		sh.ErrorCount++
	case "warn":
		sh.WarnCount++
	case "fatal":
		sh.FatalCount++
	}
	sh.recomputeScore()
	sh.mu.Unlock()
	return nil
}

func (a *ObservabilityAnalyzer) handleMetric(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	svc, _ := raw["service"].(string)
	name, _ := raw["name"].(string)
	val, _ := raw["value"].(float64)
	if svc == "" || name == "" {
		return nil
	}
	key := svc + "::" + name
	if a.MetricSeries[key] == nil {
		a.MetricSeries[key] = make(map[string]float64)
	}
	a.MetricSeries[key][hourBucket(e.Raw.OccurredAt)] += val

	// Update service throughput gauge if metric is request count
	if name == "http_requests_total" || name == "rpc_requests_total" {
		sh := a.getOrCreateService(svc)
		sh.mu.Lock()
		sh.TotalTransactions++
		sh.mu.Unlock()
	}
	return nil
}

func (a *ObservabilityAnalyzer) handleSpan(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	spanID, _ := raw["span_id"].(string)
	parentID, _ := raw["parent_span_id"].(string)
	svcName, _ := raw["service_name"].(string)
	durMs, _ := raw["duration_ms"].(float64)
	hasError, _ := raw["has_error"].(bool)

	if svcName != "" {
		sh := a.getOrCreateService(svcName)
		sh.mu.Lock()
		sh.recordDuration(durMs)
		sh.TotalTransactions++
		if hasError {
			sh.FailedTransactions++
		}
		sh.recomputeScore()
		sh.mu.Unlock()
	}

	// Infer dependency edge: if span has parent from different service
	if parentID != "" && spanID != "" {
		if parent, ok := a.openSpans[parentID]; ok {
			if parent.ServiceName != svcName {
				edgeKey := parent.ServiceName + "::" + svcName
				if a.DependencyMap[edgeKey] == nil {
					a.DependencyMap[edgeKey] = &ServiceEdge{From: parent.ServiceName, To: svcName}
				}
				edge := a.DependencyMap[edgeKey]
				edge.CallCount++
				edge.totalLatMs += durMs
				if edge.CallCount > 0 {
					edge.AvgLatMs = edge.totalLatMs / float64(edge.CallCount)
				}
				if hasError {
					edge.ErrorCount++
					edge.ErrorRate = float64(edge.ErrorCount) / float64(edge.CallCount) * 100
				}
			}
		}
	}

	// Track open spans
	if e.Raw.Type == domain.EvtSpanStarted {
		sp := &domain.SpanPayload{
			SpanID:       spanID,
			ParentSpanID: parentID,
			ServiceName:  svcName,
		}
		a.openSpans[spanID] = sp
	} else {
		delete(a.openSpans, spanID)
	}
	return nil
}

func (a *ObservabilityAnalyzer) handleError(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	fp, _ := raw["fingerprint"].(string)
	errType, _ := raw["type"].(string)
	msg, _ := raw["message"].(string)
	svc, _ := raw["service"].(string)
	env, _ := raw["environment"].(string)
	level, _ := raw["level"].(string)
	uid, _ := raw["user_id"].(string)
	cnt, _ := raw["count"].(float64)
	if cnt == 0 {
		cnt = 1
	}
	if fp == "" {
		fp = fmt.Sprintf("%s::%s::%s", svc, errType, msg[:min(50, len(msg))])
	}

	ef, ok := a.Errors[fp]
	if !ok {
		ef = &ErrorFingerprint{
			Fingerprint:   fp,
			ErrorType:     errType,
			Message:       msg,
			Service:       svc,
			Environment:   env,
			HourlyTrend:   make(map[string]int64),
			AffectedUsers: make(map[string]struct{}),
			FirstSeen:     e.Raw.OccurredAt,
		}
		a.Errors[fp] = ef
		a.errorsByService[svc] = append(a.errorsByService[svc], fp)
	}

	ef.OccurrenceCount += int64(cnt)
	ef.LastSeen = e.Raw.OccurredAt
	ef.HourlyTrend[hourBucket(e.Raw.OccurredAt)] += int64(cnt)
	if uid != "" {
		ef.AffectedUsers[uid] = struct{}{}
	}
	if e.Raw.Type == domain.EvtErrorResolved {
		ef.Resolved = true
	}

	// Compute velocity: occurrences in last 2 hours vs hour before
	hk0 := hourBucket(e.Raw.OccurredAt)
	hk1 := hourBucket(e.Raw.OccurredAt.Add(-time.Hour))
	recent := float64(ef.HourlyTrend[hk0] + ef.HourlyTrend[hk1])
	ef.VelocityPerHour = recent / 2.0

	// Reflect in service health
	sh := a.getOrCreateService(svc)
	sh.mu.Lock()
	switch level {
	case "fatal":
		sh.FatalCount++
	case "error":
		sh.ErrorCount++
	case "warning":
		sh.WarnCount++
	}
	sh.TotalLogLines++
	sh.recomputeScore()
	sh.mu.Unlock()
	return nil
}

func (a *ObservabilityAnalyzer) handleAPM(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	svc, _ := raw["service"].(string)
	durMs, _ := raw["duration_ms"].(float64)
	result, _ := raw["result"].(string)
	sqlQuery, _ := raw["slow_query_sql"].(string)
	sqlDurMs, _ := raw["db_duration_ms"].(float64)

	if svc == "" {
		return nil
	}
	sh := a.getOrCreateService(svc)
	sh.mu.Lock()
	sh.TotalTransactions++
	sh.recordDuration(durMs)
	if result == "failure" || result == "timeout" {
		sh.FailedTransactions++
	}
	sh.recomputeScore()
	sh.mu.Unlock()

	// Slow query tracking
	if sqlQuery != "" && sqlDurMs > 500 {
		a.SlowQueries = append(a.SlowQueries, SlowQuery{
			Service:    svc,
			SQL:        sqlQuery,
			DurationMs: sqlDurMs,
			DetectedAt: e.Raw.OccurredAt,
			Count:      1,
		})
		if len(a.SlowQueries) > 5000 {
			a.SlowQueries = a.SlowQueries[1:]
		}
	}
	return nil
}

func (a *ObservabilityAnalyzer) handleInfra(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	svc, _ := raw["service"].(string)
	pod, _ := raw["pod_name"].(string)
	node, _ := raw["node_name"].(string)
	reason, _ := raw["reason"].(string)
	restarts, _ := raw["restart_count"].(float64)

	sh := a.getOrCreateService(svc)
	sh.mu.Lock()

	details := map[string]interface{}{}
	switch e.Raw.Type {
	case domain.EvtInfraPodRestart:
		sh.PodRestarts += int64(restarts) + 1
		details["restarts"] = restarts
	case domain.EvtInfraOOM:
		sh.OOMKills++
	case domain.EvtInfraDeployment:
		tag, _ := raw["image_tag"].(string)
		by, _ := raw["deployed_by"].(string)
		currentErrRate := sh.ErrorRatePct
		sh.mu.Unlock()
		a.Deployments = append(a.Deployments, DeploymentRecord{
			Service:         svc,
			ImageTag:        tag,
			DeployedBy:      by,
			DeployedAt:      e.Raw.OccurredAt,
			ErrorRateBefore: currentErrRate,
		})
		return nil
	}

	sh.recomputeScore()
	sh.mu.Unlock()

	a.InfraEvents = append(a.InfraEvents, InfraEvent{
		Kind:      string(e.Raw.Type),
		Service:   svc,
		PodName:   pod,
		NodeName:  node,
		Reason:    reason,
		OccuredAt: e.Raw.OccurredAt,
		Details:   details,
	})
	if len(a.InfraEvents) > a.maxHistory {
		a.InfraEvents = a.InfraEvents[1:]
	}
	return nil
}

func (a *ObservabilityAnalyzer) handleAlert(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	alertName, _ := raw["alert_name"].(string)
	svc, _ := raw["service"].(string)
	severity, _ := raw["severity"].(string)
	desc, _ := raw["description"].(string)
	key := alertName + "::" + svc

	switch e.Raw.Type {
	case domain.EvtAlertFired:
		a.ActiveAlerts[key] = &AlertRecord{
			AlertName: alertName,
			Severity:  severity,
			Service:   svc,
			FiredAt:   e.Raw.OccurredAt,
		}
		sh := a.getOrCreateService(svc)
		sh.mu.Lock()
		sh.HasActiveAlert = true
		sh.LastAlertName = alertName
		sh.LastAlertAt = e.Raw.OccurredAt
		sh.recomputeScore()
		sh.mu.Unlock()

		// Track MTTR entry
		if a.AlertMTTRs[key] == nil {
			a.AlertMTTRs[key] = &AlertMTTR{AlertName: alertName, Service: svc}
		}
		a.AlertMTTRs[key].TotalFired++
		_ = desc

	case domain.EvtAlertResolved:
		if rec, ok := a.ActiveAlerts[key]; ok {
			rec.ResolvedAt = e.Raw.OccurredAt
			rec.TTRSeconds = e.Raw.OccurredAt.Sub(rec.FiredAt).Seconds()
			rec.IsResolved = true
			a.AlertHistory = append(a.AlertHistory, *rec)
			if len(a.AlertHistory) > a.maxHistory {
				a.AlertHistory = a.AlertHistory[1:]
			}
			delete(a.ActiveAlerts, key)

			// Update MTTR
			if m, ok := a.AlertMTTRs[key]; ok {
				m.TotalResolved++
				m.totalTTR += rec.TTRSeconds
				m.ttrSamples = append(m.ttrSamples, rec.TTRSeconds)
				m.AvgTTRSeconds = m.totalTTR / float64(m.TotalResolved)
				if len(m.ttrSamples) >= 2 {
					sorted := make([]float64, len(m.ttrSamples))
					copy(sorted, m.ttrSamples)
					sort.Float64s(sorted)
					m.P95TTRSeconds = percentile(sorted, 0.95)
				}
			}
			sh := a.getOrCreateService(svc)
			sh.mu.Lock()
			sh.HasActiveAlert = len(a.ActiveAlerts) > 0
			sh.recomputeScore()
			sh.mu.Unlock()
		}
	}
	return nil
}

func (a *ObservabilityAnalyzer) handleAdmin(e *ingestion.ParsedEvent) error {
	raw := e.Raw.Payload
	adminID, _ := raw["admin_id"].(string)
	action, _ := raw["action"].(string)
	targetType, _ := raw["target_type"].(string)
	targetID, _ := raw["target_id"].(string)
	oldVal, _ := raw["old_value"].(string)
	newVal, _ := raw["new_value"].(string)
	ip, _ := raw["ip_address"].(string)

	a.AuditLog = append(a.AuditLog, AdminAuditEntry{
		AdminID:    adminID,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Before:     oldVal,
		After:      newVal,
		IP:         ip,
		At:         e.Raw.OccurredAt,
	})
	if len(a.AuditLog) > a.maxHistory {
		a.AuditLog = a.AuditLog[1:]
	}
	return nil
}

// ─────────────────────────────────────────────
//  Query methods
// ─────────────────────────────────────────────

// TopUnhealthyServices returns services sorted by health score asc
func (a *ObservabilityAnalyzer) TopUnhealthyServices(n int) []*ServiceHealth {
	a.mu.RLock()
	defer a.mu.RUnlock()
	svcs := make([]*ServiceHealth, 0, len(a.Services))
	for _, s := range a.Services {
		svcs = append(svcs, s)
	}
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].HealthScore < svcs[j].HealthScore })
	if n < len(svcs) {
		return svcs[:n]
	}
	return svcs
}

// TopErrors returns error fingerprints sorted by occurrence desc
func (a *ObservabilityAnalyzer) TopErrors(n int, serviceFilter string) []*ErrorFingerprint {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*ErrorFingerprint, 0, len(a.Errors))
	for _, ef := range a.Errors {
		if serviceFilter != "" && ef.Service != serviceFilter {
			continue
		}
		if !ef.Resolved {
			out = append(out, ef)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].OccurrenceCount > out[j].OccurrenceCount
	})
	if n < len(out) {
		return out[:n]
	}
	return out
}

// FastGrowingErrors returns errors sorted by velocity (growth rate)
func (a *ObservabilityAnalyzer) FastGrowingErrors(n int) []*ErrorFingerprint {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*ErrorFingerprint, 0, len(a.Errors))
	for _, ef := range a.Errors {
		if !ef.Resolved {
			out = append(out, ef)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].VelocityPerHour > out[j].VelocityPerHour
	})
	if n < len(out) {
		return out[:n]
	}
	return out
}

// DependencyGraph returns the service call graph
func (a *ObservabilityAnalyzer) DependencyGraph() []*ServiceEdge {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*ServiceEdge, 0, len(a.DependencyMap))
	for _, e := range a.DependencyMap {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CallCount > out[j].CallCount })
	return out
}

// TopSlowQueries returns slowest queries grouped by SQL hash
func (a *ObservabilityAnalyzer) TopSlowQueries(n int) []SlowQuery {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]SlowQuery, len(a.SlowQueries))
	copy(out, a.SlowQueries)
	sort.Slice(out, func(i, j int) bool { return out[i].DurationMs > out[j].DurationMs })
	if n < len(out) {
		return out[:n]
	}
	return out
}

// PlatformHealthSummary returns a single aggregated health view
type PlatformHealthSummary struct {
	TotalServices     int
	HealthyServices   int // score >= 80
	DegradedServices  int // 50–79
	UnhealthyServices int // <50
	AvgHealthScore    float64
	ActiveAlerts      int
	CriticalAlerts    int
	TotalErrorsLast1h int64
	TotalFatalsLast1h int64
	ActiveDeployments int
	WorstService      string
	WorstServiceScore int
}

func (a *ObservabilityAnalyzer) PlatformHealthSummary() PlatformHealthSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()

	sum := PlatformHealthSummary{
		TotalServices:     len(a.Services),
		ActiveAlerts:      len(a.ActiveAlerts),
		WorstServiceScore: 100,
	}
	totalScore := 0.0
	for _, s := range a.Services {
		s.mu.Lock()
		totalScore += float64(s.HealthScore)
		switch {
		case s.HealthScore >= 80:
			sum.HealthyServices++
		case s.HealthScore >= 50:
			sum.DegradedServices++
		default:
			sum.UnhealthyServices++
		}
		if s.HealthScore < sum.WorstServiceScore {
			sum.WorstServiceScore = s.HealthScore
			sum.WorstService = s.ServiceName
		}
		s.mu.Unlock()
	}
	if sum.TotalServices > 0 {
		sum.AvgHealthScore = totalScore / float64(sum.TotalServices)
	}
	for _, ar := range a.ActiveAlerts {
		if ar.Severity == "critical" {
			sum.CriticalAlerts++
		}
	}
	return sum
}
