package analytics

// engine_observability.go
//
// EngineObservability — final engine embedding ALL analyzers (18 total)
// + 7 new report cards from observability data:
//   • platform_health        — service health map with scores
//   • error_intelligence     — fingerprints, velocity, fast-growing errors
//   • dependency_map         — inferred service call graph + error rates
//   • infra_stability        — pod restarts, OOM, scale events timeline
//   • alert_operations       — MTTR/MTTA, alert frequency heatmap
//   • slow_query_registry    — top slow DB queries across services
//   • deployment_impact      — deploy → error rate correlation
//
// Also adds PerformanceAuditReport — deep cross-system analysis:
//   strengths, weaknesses, recommendations, performance score

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"analytics/internal/ingestion"
)

// ═══════════════════════════════════════════════════════════════
//  EngineObservability — ALL 18 analyzers unified
// ═══════════════════════════════════════════════════════════════

type EngineObservability struct {
	*EngineElite
	Observability *ObservabilityAnalyzer
	stopObs       chan struct{}
	obsOnce       sync.Once
}

func NewEngineObservability() *EngineObservability {
	eo := &EngineObservability{
		EngineElite:   NewEngineElite(),
		Observability: NewObservabilityAnalyzer(),
		stopObs:       make(chan struct{}),
	}
	return eo
}

func (eo *EngineObservability) Stop() {
	eo.obsOnce.Do(func() {
		close(eo.stopObs)
		eo.EngineElite.Stop()
	})
}

// EventHandler — fans out to all 18 analyzers
func (eo *EngineObservability) EventHandler(ctx context.Context, ev *ingestion.ParsedEvent) error {
	type namedH struct {
		name string
		h    ingestion.EventHandler
	}
	all := []namedH{
		// Base 6
		{"trip", eo.Trip.Handle},
		{"finance", eo.Finance.Handle},
		{"coupon", eo.Coupon.Handle},
		{"driver", eo.Driver.Handle},
		{"routing", eo.Routing.Handle},
		{"user", eo.User.Handle},
		// Advanced 5
		{"surge", eo.Surge.Handle},
		{"anomaly", eo.Anomaly.Handle},
		{"cohort", eo.Cohort.Handle},
		{"geo", eo.GeoCluster.Handle},
		{"sla", eo.SLA.Handle},
		// Elite 6
		{"forecast", eo.Forecast.Handle},
		{"fraud", eo.Fraud.Handle},
		{"leakage", eo.Leakage.Handle},
		{"churn", eo.Churn.Handle},
		{"kpi", eo.KPIStream.Handle},
		{"correlation", eo.Correlation.Handle},
		// Observability
		{"observability", eo.Observability.Handle},
	}

	type res struct {
		name string
		err  error
	}
	ch := make(chan res, len(all))
	for _, h := range all {
		go func(nh namedH) {
			ch <- res{nh.name, nh.h(ctx, ev)}
		}(h)
	}
	var errs []string
	for i := 0; i < len(all); i++ {
		if r := <-ch; r.err != nil {
			errs = append(errs, fmt.Sprintf("[%s] %v", r.name, r.err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("obs handler errors: %v", errs)
	}
	return nil
}

// ═══════════════════════════════════════════════════════════════
//  ReportBuilderObservability
// ═══════════════════════════════════════════════════════════════

type ReportBuilderObservability struct {
	*ReportBuilderElite
	eo *EngineObservability
}

func NewReportBuilderObservability(eo *EngineObservability) *ReportBuilderObservability {
	return &ReportBuilderObservability{
		ReportBuilderElite: NewReportBuilderElite(eo.EngineElite),
		eo:                 eo,
	}
}

// BuildAll — all report cards: 12 base + 6 advanced + 6 elite + 7 observability + 1 performance audit = 32
func (rb *ReportBuilderObservability) BuildAll() []ReportCard {
	base := rb.ReportBuilderElite.BuildAll()
	now := time.Now()
	obs := []ReportCard{
		rb.platformHealthCard(now),
		rb.errorIntelligenceCard(now),
		rb.dependencyMapCard(now),
		rb.infraStabilityCard(now),
		rb.alertOperationsCard(now),
		rb.slowQueryCard(now),
		rb.deploymentImpactCard(now),
		rb.performanceAuditCard(now), // cross-system deep report
	}
	return append(base, obs...)
}

// ─────────────────────────────────────────────
//  Card: Platform Health
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) platformHealthCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	summary := obs.PlatformHealthSummary()
	unhealthy := obs.TopUnhealthyServices(10)

	rows := make([][]string, len(unhealthy))
	for i, s := range unhealthy {
		s.mu.Lock()
		alertStr := "—"
		if s.HasActiveAlert {
			alertStr = s.LastAlertName
		}
		rows[i] = []string{
			s.ServiceName,
			fmt.Sprintf("%d", s.HealthScore),
			fmt.Sprintf("%.1f%%", s.ErrorRatePct),
			fmt.Sprintf("%.0f ms", s.P99Ms),
			fmt.Sprintf("%.1f%%", s.AvailabilityPct),
			fmt.Sprintf("%d", s.PodRestarts),
			fmt.Sprintf("%d", s.OOMKills),
			alertStr,
		}
		s.mu.Unlock()
	}

	// Health score distribution chart
	scoreLabels := []string{"Healthy (≥80)", "Degraded (50-79)", "Unhealthy (<50)"}
	scoreVals := []float64{float64(summary.HealthyServices), float64(summary.DegradedServices), float64(summary.UnhealthyServices)}

	alerts := []Alert{}
	if summary.CriticalAlerts > 0 {
		alerts = append(alerts, Alert{Level: "critical", Message: fmt.Sprintf("%d critical alerts firing", summary.CriticalAlerts)})
	}
	if summary.UnhealthyServices > 0 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("%d services unhealthy — worst: %s (score %d)", summary.UnhealthyServices, summary.WorstService, summary.WorstServiceScore)})
	}

	return ReportCard{
		ID: "platform-health", Title: "Platform Service Health Map", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_services":   summary.TotalServices,
			"healthy":          summary.HealthyServices,
			"degraded":         summary.DegradedServices,
			"unhealthy":        summary.UnhealthyServices,
			"avg_health_score": fmt.Sprintf("%.1f/100", summary.AvgHealthScore),
			"active_alerts":    summary.ActiveAlerts,
			"critical_alerts":  summary.CriticalAlerts,
			"worst_service":    summary.WorstService,
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Service Health Distribution",
			Labels: scoreLabels,
			Series: []ChartSeries{{Name: "Services", Values: scoreVals}},
		}},
		Tables: []TableData{{
			Title:   "Most Unhealthy Services",
			Headers: []string{"Service", "Score", "Error Rate", "P99", "Availability", "Restarts", "OOMs", "Active Alert"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Error Intelligence
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) errorIntelligenceCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	topErrors := obs.TopErrors(20, "")
	fastGrowing := obs.FastGrowingErrors(10)

	topRows := make([][]string, len(topErrors))
	for i, ef := range topErrors {
		topRows[i] = []string{
			ef.Service,
			ef.ErrorType,
			truncate(ef.Message, 60),
			ef.Environment,
			fmt.Sprintf("%d", ef.OccurrenceCount),
			fmt.Sprintf("%d", len(ef.AffectedUsers)),
			fmt.Sprintf("%.1f/h", ef.VelocityPerHour),
			ef.LastSeen.Format("2006-01-02 15:04"),
		}
	}

	growingRows := make([][]string, len(fastGrowing))
	for i, ef := range fastGrowing {
		growingRows[i] = []string{
			ef.Service,
			ef.ErrorType,
			truncate(ef.Message, 50),
			fmt.Sprintf("%.1f/h", ef.VelocityPerHour),
			fmt.Sprintf("%d", ef.OccurrenceCount),
		}
	}

	// Errors by service chart
	obs.mu.RLock()
	svcErrCount := make(map[string]int64)
	for _, ef := range obs.Errors {
		if !ef.Resolved {
			svcErrCount[ef.Service] += ef.OccurrenceCount
		}
	}
	obs.mu.RUnlock()

	type sv struct {
		s string
		v int64
	}
	svs := make([]sv, 0)
	for s, v := range svcErrCount {
		svs = append(svs, sv{s, v})
	}
	sort.Slice(svs, func(i, j int) bool { return svs[i].v > svs[j].v })
	chartLabels := make([]string, len(svs))
	chartVals := make([]float64, len(svs))
	for i, sv := range svs {
		chartLabels[i] = sv.s
		chartVals[i] = float64(sv.v)
	}

	alerts := []Alert{}
	for _, ef := range fastGrowing[:min(3, len(fastGrowing))] {
		alerts = append(alerts, Alert{Level: "warning",
			Message: fmt.Sprintf("Fast-growing error in [%s]: %s (%.1f/h)", ef.Service, truncate(ef.Message, 40), ef.VelocityPerHour)})
	}

	return ReportCard{
		ID: "error-intelligence", Title: "Error Intelligence", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"unique_error_types": len(obs.Errors),
			"top_velocity_error": func() string {
				if len(fastGrowing) > 0 {
					return fastGrowing[0].Service + ": " + truncate(fastGrowing[0].Message, 40)
				}
				return "—"
			}(),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Error Occurrences by Service",
			Labels: chartLabels,
			Series: []ChartSeries{{Name: "Errors", Values: chartVals}},
		}},
		Tables: []TableData{
			{Title: "Top Errors by Occurrence", Headers: []string{"Service", "Type", "Message", "Env", "Count", "Users", "Velocity", "Last Seen"}, Rows: topRows},
			{Title: "Fast-Growing Errors 🔥", Headers: []string{"Service", "Type", "Message", "Velocity/h", "Total"}, Rows: growingRows},
		},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Dependency Map
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) dependencyMapCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	edges := obs.DependencyGraph()

	rows := make([][]string, len(edges))
	for i, e := range edges {
		rows[i] = []string{
			e.From, "→", e.To,
			fmt.Sprintf("%d", e.CallCount),
			fmt.Sprintf("%.0f ms", e.AvgLatMs),
			fmt.Sprintf("%.1f%%", e.ErrorRate),
			fmt.Sprintf("%d", e.ErrorCount),
		}
	}

	// High error-rate edges
	highErrEdges := make([]string, 0)
	for _, e := range edges {
		if e.ErrorRate > 5 {
			highErrEdges = append(highErrEdges, fmt.Sprintf("%s→%s (%.1f%% err)", e.From, e.To, e.ErrorRate))
		}
	}

	alerts := []Alert{}
	for _, msg := range highErrEdges {
		alerts = append(alerts, Alert{Level: "warning", Message: "High error rate on edge: " + msg})
	}

	return ReportCard{
		ID: "dependency-map", Title: "Service Dependency Map", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"service_edges":    len(edges),
			"high_error_edges": len(highErrEdges),
		},
		Tables: []TableData{{
			Title:   "Service Call Graph",
			Headers: []string{"From", "", "To", "Calls", "Avg Latency", "Error Rate", "Errors"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Infra Stability
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) infraStabilityCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	obs.mu.RLock()
	infraEvents := make([]InfraEvent, len(obs.InfraEvents))
	copy(infraEvents, obs.InfraEvents)
	obs.mu.RUnlock()

	// Sort by time desc
	sort.Slice(infraEvents, func(i, j int) bool { return infraEvents[i].OccuredAt.After(infraEvents[j].OccuredAt) })

	// Count by kind
	kindCount := make(map[string]int)
	for _, e := range infraEvents {
		kindCount[e.Kind]++
	}

	rows := make([][]string, min(30, len(infraEvents)))
	for i := 0; i < min(30, len(infraEvents)); i++ {
		e := infraEvents[i]
		rows[i] = []string{
			e.OccuredAt.Format("2006-01-02 15:04"),
			e.Kind,
			e.Service,
			e.PodName,
			e.NodeName,
			e.Reason,
		}
	}

	kindLabels := make([]string, 0)
	kindVals := make([]float64, 0)
	for k, v := range kindCount {
		kindLabels = append(kindLabels, k)
		kindVals = append(kindVals, float64(v))
	}

	alerts := []Alert{}
	if kindCount["infra.oom_killed"] > 0 {
		alerts = append(alerts, Alert{Level: "critical", Message: fmt.Sprintf("%d OOM kills detected", kindCount["infra.oom_killed"])})
	}
	if kindCount["infra.pod_restart"] > 10 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("%d pod restarts detected", kindCount["infra.pod_restart"])})
	}

	return ReportCard{
		ID: "infra-stability", Title: "Infrastructure Stability", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_infra_events": len(infraEvents),
			"oom_kills":          kindCount["infra.oom_killed"],
			"pod_restarts":       kindCount["infra.pod_restart"],
			"deployments":        len(obs.Deployments),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Infra Events by Type",
			Labels: kindLabels,
			Series: []ChartSeries{{Name: "Count", Values: kindVals}},
		}},
		Tables: []TableData{{
			Title:   "Recent Infra Events",
			Headers: []string{"Time", "Kind", "Service", "Pod", "Node", "Reason"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Alert Operations (MTTR)
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) alertOperationsCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	obs.mu.RLock()
	mttrMap := obs.AlertMTTRs
	active := obs.ActiveAlerts
	obs.mu.RUnlock()

	mttrRows := make([][]string, 0, len(mttrMap))
	for _, m := range mttrMap {
		resolveRate := 0.0
		if m.TotalFired > 0 {
			resolveRate = float64(m.TotalResolved) / float64(m.TotalFired) * 100
		}
		mttrRows = append(mttrRows, []string{
			m.AlertName, m.Service,
			fmt.Sprintf("%d", m.TotalFired),
			fmt.Sprintf("%d", m.TotalResolved),
			fmt.Sprintf("%.1f min", m.AvgTTRSeconds/60),
			fmt.Sprintf("%.1f min", m.P95TTRSeconds/60),
			fmt.Sprintf("%.0f%%", resolveRate),
		})
	}
	sort.Slice(mttrRows, func(i, j int) bool { return mttrRows[i][4] > mttrRows[j][4] }) // sort by avg TTR desc

	activeRows := make([][]string, 0, len(active))
	for _, ar := range active {
		activeRows = append(activeRows, []string{
			ar.AlertName, ar.Severity, ar.Service,
			ar.FiredAt.Format("2006-01-02 15:04"),
			fmt.Sprintf("%.0f min ago", now.Sub(ar.FiredAt).Minutes()),
		})
	}

	alerts := []Alert{}
	for _, ar := range active {
		if ar.Severity == "critical" {
			alerts = append(alerts, Alert{Level: "critical",
				Message: fmt.Sprintf("ACTIVE: %s on %s (firing %.0f min)", ar.AlertName, ar.Service, now.Sub(ar.FiredAt).Minutes())})
		}
	}

	return ReportCard{
		ID: "alert-operations", Title: "Alert Operations (MTTR)", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"active_alerts": len(active),
			"alert_types":   len(mttrMap),
		},
		Tables: []TableData{
			{Title: "🔴 Active Alerts", Headers: []string{"Name", "Severity", "Service", "Fired", "Duration"}, Rows: activeRows},
			{Title: "MTTR by Alert", Headers: []string{"Alert", "Service", "Fired", "Resolved", "Avg TTR", "P95 TTR", "Resolve Rate"}, Rows: mttrRows},
		},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Slow Query Registry
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) slowQueryCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	queries := obs.TopSlowQueries(20)

	rows := make([][]string, len(queries))
	for i, q := range queries {
		rows[i] = []string{
			q.Service,
			truncate(q.SQL, 80),
			fmt.Sprintf("%.0f ms", q.DurationMs),
			q.DetectedAt.Format("2006-01-02 15:04"),
		}
	}

	alerts := []Alert{}
	if len(queries) > 0 && queries[0].DurationMs > 5000 {
		alerts = append(alerts, Alert{Level: "warning",
			Message: fmt.Sprintf("Slowest query %.0fms in service [%s]", queries[0].DurationMs, queries[0].Service)})
	}

	return ReportCard{
		ID: "slow-query-registry", Title: "Slow Query Registry", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_slow_queries": len(obs.SlowQueries),
			"worst_ms": func() float64 {
				if len(queries) > 0 {
					return queries[0].DurationMs
				}
				return 0
			}(),
		},
		Tables: []TableData{{
			Title:   "Top Slow Queries",
			Headers: []string{"Service", "SQL", "Duration", "Detected"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Deployment Impact
// ─────────────────────────────────────────────

func (rb *ReportBuilderObservability) deploymentImpactCard(now time.Time) ReportCard {
	obs := rb.eo.Observability
	obs.mu.RLock()
	deploys := make([]DeploymentRecord, len(obs.Deployments))
	copy(deploys, obs.Deployments)
	obs.mu.RUnlock()

	sort.Slice(deploys, func(i, j int) bool { return deploys[i].DeployedAt.After(deploys[j].DeployedAt) })

	rows := make([][]string, min(20, len(deploys)))
	degraded := 0
	for i := 0; i < min(20, len(deploys)); i++ {
		d := deploys[i]
		impact := d.Impact
		if impact == "" {
			impact = "pending"
		}
		if impact == "degraded" {
			degraded++
		}
		rows[i] = []string{
			d.Service, d.ImageTag, d.DeployedBy,
			d.DeployedAt.Format("2006-01-02 15:04"),
			fmt.Sprintf("%.2f%%", d.ErrorRateBefore),
			fmt.Sprintf("%.2f%%", d.ErrorRateAfter),
			impact,
		}
	}

	alerts := []Alert{}
	if degraded > 0 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("%d recent deployments caused degradation", degraded)})
	}

	return ReportCard{
		ID: "deployment-impact", Title: "Deployment Impact Analysis", Category: "observability",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_deployments": len(deploys),
			"degraded":          degraded,
		},
		Tables: []TableData{{
			Title:   "Recent Deployments",
			Headers: []string{"Service", "Tag", "By", "Time", "Error% Before", "Error% After", "Impact"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────
//  Card: Performance Audit Report (cross-system)
// ─────────────────────────────────────────────

type AuditFinding struct {
	Category       string // "strength" | "weakness" | "opportunity" | "risk"
	Priority       int    // 1=critical, 2=high, 3=medium, 4=low
	Title          string
	Description    string
	Metric         string
	Value          string
	Recommendation string
}

func (rb *ReportBuilderObservability) performanceAuditCard(now time.Time) ReportCard {
	findings := rb.gatherAuditFindings(now)

	// Sort by category then priority
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Category != findings[j].Category {
			order := map[string]int{"risk": 0, "weakness": 1, "opportunity": 2, "strength": 3}
			return order[findings[i].Category] < order[findings[j].Category]
		}
		return findings[i].Priority < findings[j].Priority
	})

	rows := make([][]string, len(findings))
	for i, f := range findings {
		priStr := []string{"", "🔴 Critical", "🟠 High", "🟡 Medium", "🟢 Low"}[f.Priority]
		rows[i] = []string{
			f.Category, priStr, f.Title, f.Value, f.Recommendation,
		}
	}

	// Score breakdown
	counts := map[string]int{"strength": 0, "weakness": 0, "opportunity": 0, "risk": 0}
	for _, f := range findings {
		counts[f.Category]++
	}

	// Overall performance score (weighted)
	baseScore := 100
	for _, f := range findings {
		if f.Category == "risk" {
			baseScore -= (5 - f.Priority) * 8
		} else if f.Category == "weakness" {
			baseScore -= (5 - f.Priority) * 4
		}
	}
	perfScore := max64int(0, min64int(100, int64(baseScore)))

	alerts := []Alert{}
	for _, f := range findings {
		if f.Category == "risk" && f.Priority == 1 {
			alerts = append(alerts, Alert{Level: "critical", Message: f.Title + ": " + f.Description})
		}
	}

	return ReportCard{
		ID: "performance-audit", Title: "🔍 Performance Audit Report", Category: "audit",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"performance_score": fmt.Sprintf("%d/100", perfScore),
			"strengths":         counts["strength"],
			"weaknesses":        counts["weakness"],
			"opportunities":     counts["opportunity"],
			"risks":             counts["risk"],
			"total_findings":    len(findings),
		},
		Tables: []TableData{{
			Title:   "Audit Findings — Strengths · Weaknesses · Opportunities · Risks (SWOR)",
			Headers: []string{"Category", "Priority", "Finding", "Metric Value", "Recommendation"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// gatherAuditFindings synthesises insights from ALL 18 analyzers
func (rb *ReportBuilderObservability) gatherAuditFindings(now time.Time) []AuditFinding {
	findings := make([]AuditFinding, 0, 40)

	// ── TRIP / ORDER ──────────────────────────────────
	trip := rb.eo.Trip.Overall()
	trip.mu.RLock()
	totalOrders := trip.TotalOrders
	completed := trip.CompletedOrders
	cancelled := trip.CancelledOrders
	avgFare := trip.AvgFare
	trip.mu.RUnlock()

	completionRate := safeDivide(float64(completed), float64(totalOrders)) * 100
	cancelRate := safeDivide(float64(cancelled), float64(totalOrders)) * 100

	if completionRate >= 85 {
		findings = append(findings, AuditFinding{"strength", 4, "High Trip Completion Rate",
			"Platform maintains healthy trip completion", "completion_rate", fmt.Sprintf("%.1f%%", completionRate),
			"Maintain driver supply in peak zones"})
	}
	if cancelRate > 20 {
		findings = append(findings, AuditFinding{"risk", 1, "Critical Cancel Rate",
			"Cancel rate exceeds 20% — major revenue loss", "cancel_rate", fmt.Sprintf("%.1f%%", cancelRate),
			"Investigate cancel reasons; improve driver-side acceptance incentives"})
	} else if cancelRate > 10 {
		findings = append(findings, AuditFinding{"weakness", 2, "Elevated Cancel Rate",
			"Cancel rate above 10% industry baseline", "cancel_rate", fmt.Sprintf("%.1f%%", cancelRate),
			"Add cancel reason tracking; penalise repeated driver cancels"})
	}

	// ── FINANCIAL ────────────────────────────────────
	fin := rb.eo.Finance.Snapshot()
	fin.mu.RLock()
	gross := fin.GrossRevenue
	commRate := fin.CommissionRate
	debt := fin.TotalDriverDebt
	refunds := fin.TotalRefunds
	failedPay := fin.FailedPayments
	fin.mu.RUnlock()

	if commRate >= 18 && commRate <= 25 {
		findings = append(findings, AuditFinding{"strength", 4, "Healthy Commission Rate",
			"Commission within optimal 18–25% range", "commission_rate", fmt.Sprintf("%.1f%%", commRate),
			"No immediate action needed"})
	}
	if debt > 50_000 {
		findings = append(findings, AuditFinding{"risk", 2, "High Driver Debt Outstanding",
			"Driver debt exceeds safe threshold", "total_debt", fmt.Sprintf("%.2f", debt),
			"Enforce auto-deduction; escalate overdue accounts to collections"})
	}
	if gross > 0 && safeDivide(refunds, gross)*100 > 5 {
		findings = append(findings, AuditFinding{"weakness", 2, "High Refund Rate",
			"Refunds exceed 5% of gross revenue", "refund_pct", fmt.Sprintf("%.1f%%", safeDivide(refunds, gross)*100),
			"Audit refund approval process; add fraud check on refund requests"})
	}
	if failedPay > 100 {
		findings = append(findings, AuditFinding{"weakness", 3, "Payment Failures",
			"Significant failed payment count", "failed_payments", fmt.Sprintf("%d", failedPay),
			"Check payment gateway uptime; add retry logic with exponential backoff"})
	}

	// ── LEAKAGE ──────────────────────────────────────
	totalLeakage := rb.eo.Leakage.TotalLeakage()
	if gross > 0 && totalLeakage > 0 {
		leakPct := safeDivide(totalLeakage, gross) * 100
		if leakPct > 3 {
			findings = append(findings, AuditFinding{"risk", 1, "Revenue Leakage Above 3%",
				"Coupon abuse + commission shortfalls draining revenue", "leakage_pct", fmt.Sprintf("%.1f%%", leakPct),
				"Restrict coupon stacking; audit commission billing per invoice"})
		} else {
			findings = append(findings, AuditFinding{"weakness", 3, "Minor Revenue Leakage",
				"Small leakage from discount/promo abuse", "leakage_pct", fmt.Sprintf("%.1f%%", leakPct),
				"Tighten promo triangle detection rules"})
		}
	}

	// ── FRAUD ────────────────────────────────────────
	fraudCases := rb.eo.Fraud.RecentCases(1000, 0.5)
	if len(fraudCases) > 50 {
		findings = append(findings, AuditFinding{"risk", 2, "High Fraud Case Volume",
			"50+ high-confidence fraud cases detected", "fraud_cases", fmt.Sprintf("%d", len(fraudCases)),
			"Enable real-time block on velocity breach; add geo-jump hard block"})
	}

	// ── ROUTING ──────────────────────────────────────
	rs := rb.eo.Routing.Stats()
	rs.mu.RLock()
	matchRate := safeDivide(float64(rs.SuccessfulMatches), float64(rs.TotalRoutingRequests)) * 100
	avgMatchMs := rs.AvgMatchTimeMs
	rs.mu.RUnlock()

	if matchRate >= 90 {
		findings = append(findings, AuditFinding{"strength", 4, "Excellent Driver Match Rate",
			"Match rate above 90%", "match_rate", fmt.Sprintf("%.1f%%", matchRate),
			"Maintain current zone coverage strategies"})
	} else if matchRate < 75 {
		findings = append(findings, AuditFinding{"risk", 2, "Poor Driver Match Rate",
			"Match rate below 75% means high user frustration", "match_rate", fmt.Sprintf("%.1f%%", matchRate),
			"Expand driver recruitment in low-supply zones; review dispatch algorithm"})
	}
	if avgMatchMs > 5000 {
		findings = append(findings, AuditFinding{"weakness", 2, "Slow Driver Matching",
			"Average matching >5s degrades user experience", "avg_match_ms", fmt.Sprintf("%.0f ms", avgMatchMs),
			"Optimise routing algorithm; increase search radius progressively"})
	}

	// ── SLA ──────────────────────────────────────────
	slaBreaches := rb.eo.SLA.BreachReport(5.0)
	if len(slaBreaches) == 0 {
		findings = append(findings, AuditFinding{"strength", 4, "All Services Within SLA",
			"No service is exceeding SLA budget", "sla_breaches", "0",
			"Review SLA budgets quarterly to ensure they remain challenging"})
	} else {
		for _, s := range slaBreaches {
			rate := safeDivide(float64(s.TotalBreaches), float64(s.TotalObs)) * 100
			findings = append(findings, AuditFinding{"weakness", 2,
				fmt.Sprintf("SLA Breach: %s", s.Service),
				fmt.Sprintf("Service %.1f%% of requests exceed SLA budget", rate),
				"breach_rate", fmt.Sprintf("%.1f%% P99=%.0fms", rate, s.P99),
				fmt.Sprintf("Profile %s for bottlenecks; add caching or DB indexes", s.Service)})
		}
	}

	// ── CHURN ────────────────────────────────────────
	churnSummary := rb.eo.Churn.Summary(now)
	critDriverChurn := churnSummary["driver"][ChurnCritical]
	critUserChurn := churnSummary["user"][ChurnCritical]
	if critDriverChurn > 10 {
		findings = append(findings, AuditFinding{"risk", 2, "Driver Churn Crisis",
			fmt.Sprintf("%d drivers at critical churn risk", critDriverChurn),
			"critical_churn_drivers", fmt.Sprintf("%d", critDriverChurn),
			"Launch driver loyalty programme; bonus top earners"})
	}
	if critUserChurn > 50 {
		findings = append(findings, AuditFinding{"weakness", 3, "User Retention Declining",
			fmt.Sprintf("%d users at critical churn risk", critUserChurn),
			"critical_churn_users", fmt.Sprintf("%d", critUserChurn),
			"Send personalised re-engagement push + coupon for first new trip"})
	}

	// ── OBSERVABILITY ────────────────────────────────
	obsSummary := rb.eo.Observability.PlatformHealthSummary()
	if obsSummary.UnhealthyServices > 0 {
		findings = append(findings, AuditFinding{"risk", 2, "Unhealthy Services Detected",
			fmt.Sprintf("%d services with health score <50", obsSummary.UnhealthyServices),
			"unhealthy_services", fmt.Sprintf("%d (worst: %s score=%d)", obsSummary.UnhealthyServices, obsSummary.WorstService, obsSummary.WorstServiceScore),
			"Investigate error logs + pod restarts for " + obsSummary.WorstService})
	}
	if obsSummary.CriticalAlerts > 0 {
		findings = append(findings, AuditFinding{"risk", 1, "Active Critical Alerts",
			fmt.Sprintf("%d critical alerts currently firing", obsSummary.CriticalAlerts),
			"critical_alerts", fmt.Sprintf("%d", obsSummary.CriticalAlerts),
			"Escalate to on-call immediately; check runbooks"})
	}
	fastErrors := rb.eo.Observability.FastGrowingErrors(1)
	if len(fastErrors) > 0 && fastErrors[0].VelocityPerHour > 100 {
		findings = append(findings, AuditFinding{"risk", 1, "Rapidly Growing Error",
			fmt.Sprintf("Error in [%s] growing at %.0f/hour", fastErrors[0].Service, fastErrors[0].VelocityPerHour),
			"error_velocity", fmt.Sprintf("%.0f/h", fastErrors[0].VelocityPerHour),
			"Immediately investigate and potentially trigger rollback"})
	}

	// ── SURGE ────────────────────────────────────────
	surgeStats := rb.eo.Surge.Stats()
	surgeStats.mu.RLock()
	peakSurge := surgeStats.PeakScore
	surgeStats.mu.RUnlock()
	if peakSurge > 2.5 {
		findings = append(findings, AuditFinding{"opportunity", 3, "High Surge Demand Zones",
			"Demand significantly outpacing supply in peak zones", "peak_surge", fmt.Sprintf("%.2fx", peakSurge),
			"Proactively notify nearby offline drivers; increase incentive for peak zones"})
	}

	// ── CORRELATION ──────────────────────────────────
	corrMatrix := rb.eo.Correlation.CorrelationMatrix(now)
	for _, r := range corrMatrix[:min(5, len(corrMatrix))] {
		if r.Strength == "very_strong" && r.LagHours > 0 {
			findings = append(findings, AuditFinding{"opportunity", 3,
				"Leading Indicator Detected",
				r.Interpretation,
				"pearson_r", fmt.Sprintf("%.2f lag=%dh", r.PearsonR, r.LagHours),
				fmt.Sprintf("Use %s as early warning for %s — build automated alert", r.SeriesA, r.SeriesB)})
		}
	}

	// ── FARE ─────────────────────────────────────────
	if avgFare > 0 {
		findings = append(findings, AuditFinding{"strength", 4, "Stable Average Fare",
			"Average fare within operational norms", "avg_fare", fmt.Sprintf("%.2f", avgFare),
			"Monitor for fare compression during heavy promotion periods"})
	}

	return findings
}

// ─────────────────────────────────────────────
//  Helpers
// ─────────────────────────────────────────────

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func max64int(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64int(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
