package analytics

// engine_advanced.go
//
// EngineAdvanced embeds the base Engine and adds 5 new analyzers.
// ReportBuilderAdvanced extends ReportBuilder with:
//   - 5 new specialized cards
//   - 1 cross-analyzer "Executive Summary" card that synthesises everything

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"analytics/internal/ingestion"
)

// ═══════════════════════════════════════════════════════════════
//  EngineAdvanced — drop-in replacement for Engine
//  All 11 analyzers, single EventHandler entry point
// ═══════════════════════════════════════════════════════════════

type EngineAdvanced struct {
	*Engine // embed base (Trip, Finance, Coupon, Driver, Routing, User)

	Surge      *SurgeAnalyzer
	Anomaly    *AnomalyAnalyzer
	Cohort     *CohortAnalyzer
	GeoCluster *GeoClusterAnalyzer
	SLA        *SLAAnalyzer

	// Background recompute ticker stop channel
	stopRecompute chan struct{}
}

func NewEngineAdvanced() *EngineAdvanced {
	ea := &EngineAdvanced{
		Engine:        NewEngine(),
		Surge:         NewSurgeAnalyzer(),
		Anomaly:       NewAnomalyAnalyzer(),
		Cohort:        NewCohortAnalyzer(),
		GeoCluster:    NewGeoClusterAnalyzer(),
		SLA:           NewSLAAnalyzer(),
		stopRecompute: make(chan struct{}),
	}
	// Launch background geo recompute every 30s
	go ea.recomputeLoop()
	return ea
}

func (ea *EngineAdvanced) recomputeLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			ea.GeoCluster.Recompute(50)
		case <-ea.stopRecompute:
			return
		}
	}
}

func (ea *EngineAdvanced) Stop() {
	close(ea.stopRecompute)
}

// EventHandler overrides base — fans out to all 11 analyzers concurrently
func (ea *EngineAdvanced) EventHandler(ctx context.Context, ev *ingestion.ParsedEvent) error {
	type namedHandler struct {
		name    string
		handler ingestion.EventHandler
	}
	all := []namedHandler{
		{"trip", ea.Trip.Handle},
		{"finance", ea.Finance.Handle},
		{"coupon", ea.Coupon.Handle},
		{"driver", ea.Driver.Handle},
		{"routing", ea.Routing.Handle},
		{"user", ea.User.Handle},
		{"surge", ea.Surge.Handle},
		{"anomaly", ea.Anomaly.Handle},
		{"cohort", ea.Cohort.Handle},
		{"geo", ea.GeoCluster.Handle},
		{"sla", ea.SLA.Handle},
	}

	type result struct {
		name string
		err  error
	}
	results := make(chan result, len(all))
	for _, h := range all {
		go func(nh namedHandler) {
			results <- result{nh.name, nh.handler(ctx, ev)}
		}(h)
	}

	var errs []string
	for i := 0; i < len(all); i++ {
		if r := <-results; r.err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", r.name, r.err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("analyzer errors: %v", errs)
	}
	return nil
}

// ═══════════════════════════════════════════════════════════════
//  ReportBuilderAdvanced
// ═══════════════════════════════════════════════════════════════

type ReportBuilderAdvanced struct {
	*ReportBuilder
	ea *EngineAdvanced
}

func NewReportBuilderAdvanced(ea *EngineAdvanced) *ReportBuilderAdvanced {
	return &ReportBuilderAdvanced{
		ReportBuilder: NewReportBuilder(ea.Engine),
		ea:            ea,
	}
}

// BuildAll returns base cards + 6 advanced cards
func (rb *ReportBuilderAdvanced) BuildAll() []ReportCard {
	base := rb.ReportBuilder.BuildAll()
	now := time.Now()
	advanced := []ReportCard{
		rb.surgeCard(now),
		rb.anomalyCard(now),
		rb.cohortRetentionCard(now),
		rb.geoHeatmapCard(now),
		rb.slaCard(now),
		rb.executiveSummaryCard(now),
	}
	return append(base, advanced...)
}

// ─────────────────────────────────────────────────────────────
//  Card: Surge Pricing Intelligence
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderAdvanced) surgeCard(now time.Time) ReportCard {
	sa := rb.ea.Surge
	topZones := sa.TopSurgeZones(15)

	rows := make([][]string, len(topZones))
	for i, z := range topZones {
		rows[i] = []string{
			z.Zone,
			fmt.Sprintf("%.2fx", z.Multiplier),
			fmt.Sprintf("%.2f", z.SurgeScore),
			fmt.Sprintf("%d", z.Demand),
			fmt.Sprintf("%d", z.Supply),
			fmt.Sprintf("%d", z.Fulfillment),
			fmt.Sprintf("%d", z.MissedTrips),
		}
	}

	// Surge score chart per zone
	labels := make([]string, len(topZones))
	multipliers := make([]float64, len(topZones))
	missed := make([]float64, len(topZones))
	for i, z := range topZones {
		labels[i] = z.Zone
		multipliers[i] = z.Multiplier
		missed[i] = float64(z.MissedTrips)
	}

	alerts := []Alert{}
	stats := sa.Stats()
	stats.mu.RLock()
	if stats.PeakScore > 2.5 {
		alerts = append(alerts, Alert{
			Level:   "critical",
			Message: fmt.Sprintf("Zone '%s' surge at %.2fx — demand severely outpaces supply", stats.PeakZone, stats.PeakScore),
		})
	}
	for zone, mult := range stats.CurrentSurgeByZone {
		if mult > 1.8 {
			alerts = append(alerts, Alert{
				Level:   "warning",
				Message: fmt.Sprintf("Zone '%s' currently at %.2fx surge multiplier", zone, mult),
			})
		}
	}
	stats.mu.RUnlock()

	return ReportCard{
		ID: "surge-intelligence", Title: "Surge Pricing Intelligence", Category: "surge",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"peak_surge_zone":  stats.PeakZone,
			"peak_surge_score": fmt.Sprintf("%.2f", stats.PeakScore),
			"peak_slot":        stats.PeakSlot,
			"zones_tracked":    len(sa.Stats().Slots),
		},
		Charts: []ChartData{
			{
				Type: "bar", Title: "Current Surge Multiplier by Zone",
				Labels: labels,
				Series: []ChartSeries{
					{Name: "Multiplier", Values: multipliers},
					{Name: "Missed Trips", Values: missed},
				},
			},
		},
		Tables: []TableData{{
			Title:   "Top Surge Zones",
			Headers: []string{"Zone", "Multiplier", "Score", "Demand", "Supply", "Fulfilled", "Missed"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Anomaly Detection Feed
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderAdvanced) anomalyCard(now time.Time) ReportCard {
	aa := rb.ea.Anomaly
	recent := aa.RecentAnomalies(50)
	series := aa.SeriesSnapshot()

	rows := make([][]string, 0, len(recent))
	critCount, warnCount := 0, 0
	for _, a := range recent {
		rows = append(rows, []string{
			a.DetectedAt.Format("2006-01-02 15:04:05"),
			string(a.Level),
			a.Metric,
			fmt.Sprintf("%.2f", a.Value),
			fmt.Sprintf("%.2f", a.Mean),
			fmt.Sprintf("%.2f", a.StdDev),
			fmt.Sprintf("%.2f", a.ZScore),
			a.ContextID,
		})
		if a.Level == AnomalyCritical {
			critCount++
		} else {
			warnCount++
		}
	}

	// Most volatile metrics
	type volatility struct {
		metric string
		stddev float64
		count  float64
	}
	vols := make([]volatility, 0, len(series))
	for m, s := range series {
		vols = append(vols, volatility{m, s["stddev"], s["count"]})
	}
	sort.Slice(vols, func(i, j int) bool { return vols[i].stddev > vols[j].stddev })

	metricLabels := make([]string, 0, len(vols))
	stddevVals := make([]float64, 0, len(vols))
	for _, v := range vols {
		metricLabels = append(metricLabels, v.metric)
		stddevVals = append(stddevVals, v.stddev)
	}

	alerts := []Alert{}
	if critCount > 0 {
		alerts = append(alerts, Alert{Level: "critical", Message: fmt.Sprintf("%d critical anomalies detected in recent feed", critCount)})
	}
	if warnCount > 5 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("%d warning-level anomalies in last 50 events", warnCount)})
	}

	return ReportCard{
		ID: "anomaly-detection", Title: "Anomaly Detection (Z-Score / EWM)", Category: "anomaly",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"recent_anomalies": len(recent),
			"critical_count":   critCount,
			"warning_count":    warnCount,
			"metrics_tracked":  len(series),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Metric Volatility (StdDev)",
			Labels: metricLabels,
			Series: []ChartSeries{{Name: "StdDev", Values: stddevVals}},
		}},
		Tables: []TableData{{
			Title:   "Recent Anomaly Events",
			Headers: []string{"Time", "Level", "Metric", "Value", "Mean", "StdDev", "Z-Score", "Context"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Cohort Retention Matrix
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderAdvanced) cohortRetentionCard(now time.Time) ReportCard {
	ca := rb.ea.Cohort
	matrix := ca.Matrix(12) // 12 weeks

	if len(matrix) == 0 {
		return ReportCard{
			ID: "cohort-retention", Title: "Cohort Retention Matrix", Category: "cohort",
			GeneratedAt: now,
			Summary:     map[string]interface{}{"status": "insufficient_data"},
		}
	}

	// Build table: rows = cohorts, cols = Week 0..12
	maxOffset := 12
	headers := []string{"Cohort", "Size"}
	for i := 0; i <= maxOffset; i++ {
		headers = append(headers, fmt.Sprintf("W%d", i))
	}

	rows := make([][]string, len(matrix))
	for i, row := range matrix {
		r := []string{row.CohortWeek, fmt.Sprintf("%d", row.CohortSize)}
		for o := 0; o <= maxOffset; o++ {
			if pct, ok := row.RetentionPct[o]; ok {
				r = append(r, fmt.Sprintf("%.1f%%", pct))
			} else {
				r = append(r, "—")
			}
		}
		rows[i] = r
	}

	// Week-1 retention average across all cohorts
	var w1Total float64
	var w1Count int
	for _, row := range matrix {
		if pct, ok := row.RetentionPct[1]; ok && row.CohortSize > 0 {
			w1Total += pct
			w1Count++
		}
	}
	avgW1 := 0.0
	if w1Count > 0 {
		avgW1 = w1Total / float64(w1Count)
	}

	alerts := []Alert{}
	if avgW1 < 20 && w1Count > 0 {
		alerts = append(alerts, Alert{Level: "critical", Message: fmt.Sprintf("Week-1 retention avg %.1f%% — user activation is critically low", avgW1)})
	} else if avgW1 < 40 && w1Count > 0 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("Week-1 retention avg %.1f%% — consider onboarding improvements", avgW1)})
	}

	return ReportCard{
		ID: "cohort-retention", Title: "Cohort Retention Matrix (Weekly)", Category: "cohort",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"cohorts_tracked":     len(matrix),
			"avg_week1_retention": fmt.Sprintf("%.1f%%", avgW1),
		},
		Tables: []TableData{{
			Title:   "Cohort × Week Retention",
			Headers: headers,
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Geo Heatmap (Pickup / Dropoff Density)
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderAdvanced) geoHeatmapCard(now time.Time) ReportCard {
	ga := rb.ea.GeoCluster
	ga.Recompute(30) // ensure fresh on report generation

	s := ga.Stats()
	s.mu.RLock()
	topPickups := s.TopPickupCells
	topDropoffs := s.TopDropoffCells
	topDensity := s.TopDensityCells
	totalCells := len(s.Cells)
	s.mu.RUnlock()

	toRows := func(cells []GeoCell, kind string) [][]string {
		rows := make([][]string, len(cells))
		for i, c := range cells {
			rows[i] = []string{
				fmt.Sprintf("%d", i+1),
				fmt.Sprintf("%.4f", c.LatBucket),
				fmt.Sprintf("%.4f", c.LngBucket),
				fmt.Sprintf("%d", c.Pickups),
				fmt.Sprintf("%d", c.Dropoffs),
				fmt.Sprintf("%d", c.Density),
			}
		}
		return rows
	}

	// Density chart (top 20 cells by density)
	labels := make([]string, len(topDensity))
	pickupVals := make([]float64, len(topDensity))
	dropoffVals := make([]float64, len(topDensity))
	for i, c := range topDensity {
		labels[i] = fmt.Sprintf("%.3f,%.3f", c.LatBucket, c.LngBucket)
		pickupVals[i] = float64(c.Pickups)
		dropoffVals[i] = float64(c.Dropoffs)
	}

	return ReportCard{
		ID: "geo-heatmap", Title: "Geo Heatmap — Pickup & Dropoff Density", Category: "geo",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_cells_active": totalCells,
			"grid_resolution":    fmt.Sprintf("~%.0fm × %.0fm", geoGridRes*111_000, geoGridRes*111_000),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Top 20 Dense Cells (Pickup vs Dropoff)",
			Labels: labels,
			Series: []ChartSeries{
				{Name: "Pickups", Values: pickupVals},
				{Name: "Dropoffs", Values: dropoffVals},
			},
		}},
		Tables: []TableData{
			{
				Title:   "Top Pickup Hotspots",
				Headers: []string{"#", "Lat", "Lng", "Pickups", "Dropoffs", "Density"},
				Rows:    toRows(topPickups, "pickup"),
			},
			{
				Title:   "Top Dropoff Hotspots",
				Headers: []string{"#", "Lat", "Lng", "Pickups", "Dropoffs", "Density"},
				Rows:    toRows(topDropoffs, "dropoff"),
			},
		},
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: SLA Performance
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderAdvanced) slaCard(now time.Time) ReportCard {
	sa := rb.ea.SLA
	snap := sa.Snapshot()
	breaches := sa.BreachReport(5.0) // flag if breach rate > 5%

	rows := make([][]string, 0, len(snap))
	for _, s := range snap {
		if s.TotalObs == 0 {
			continue
		}
		breachRate := float64(s.TotalBreaches) / float64(s.TotalObs) * 100
		rows = append(rows, []string{
			s.Service,
			fmt.Sprintf("%d", s.TotalObs),
			fmt.Sprintf("%.1f%%", breachRate),
			fmt.Sprintf("%.0f ms", s.P50),
			fmt.Sprintf("%.0f ms", s.P95),
			fmt.Sprintf("%.0f ms", s.P99),
			fmt.Sprintf("%.0f ms", s.Pmax),
			fmt.Sprintf("%.0f ms", s.SLAThresholdMs),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })

	// Chart: P50/P95/P99 per service
	serviceNames := make([]string, 0)
	p50vals := make([]float64, 0)
	p95vals := make([]float64, 0)
	p99vals := make([]float64, 0)
	for name, s := range snap {
		if s.TotalObs == 0 {
			continue
		}
		serviceNames = append(serviceNames, name)
		p50vals = append(p50vals, s.P50)
		p95vals = append(p95vals, s.P95)
		p99vals = append(p99vals, s.P99)
	}

	alerts := []Alert{}
	for _, b := range breaches {
		rate := float64(b.TotalBreaches) / float64(b.TotalObs) * 100
		level := "warning"
		if rate > 15 {
			level = "critical"
		}
		alerts = append(alerts, Alert{
			Level:   level,
			Message: fmt.Sprintf("Service '%s' breach rate %.1f%% (P99=%.0fms, SLA=%.0fms)", b.Service, rate, b.P99, b.SLAThresholdMs),
		})
	}

	return ReportCard{
		ID: "sla-performance", Title: "SLA & Latency Performance", Category: "sla",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"services_monitored": len(snap),
			"services_breaching": len(breaches),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Latency Percentiles by Service (ms)",
			Labels: serviceNames,
			Series: []ChartSeries{
				{Name: "P50", Values: p50vals},
				{Name: "P95", Values: p95vals},
				{Name: "P99", Values: p99vals},
			},
		}},
		Tables: []TableData{{
			Title:   "SLA Performance by Service",
			Headers: []string{"Service", "Obs", "Breach%", "P50", "P95", "P99", "Max", "SLA Budget"},
			Rows:    rows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Executive Summary — cross-analyzer synthesis
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderAdvanced) executiveSummaryCard(now time.Time) ReportCard {
	// Pull data from all analyzers
	trip := rb.ea.Trip.Overall()
	trip.mu.RLock()
	totalOrders := trip.TotalOrders
	completed := trip.CompletedOrders
	cancelled := trip.CancelledOrders
	avgFare := trip.AvgFare
	trip.mu.RUnlock()

	fin := rb.ea.Finance.Snapshot()
	fin.mu.RLock()
	gross := fin.GrossRevenue
	net := fin.NetRevenue
	debt := fin.TotalDriverDebt
	failedPayments := fin.FailedPayments
	fin.mu.RUnlock()

	cs := rb.ea.Coupon.Stats()
	cs.mu.RLock()
	couponUsed := cs.TotalUsed
	pointsEarned := cs.TotalPointsEarned
	cs.mu.RUnlock()

	da := rb.ea.Driver
	da.mu.RLock()
	onlineDrivers := da.TotalOnlineDrivers
	fleetRating := da.AvgFleetRating
	da.mu.RUnlock()

	rs := rb.ea.Routing.Stats()
	rs.mu.RLock()
	routingRequests := rs.TotalRoutingRequests
	noDriver := rs.NoDriverFound
	rs.mu.RUnlock()

	us := rb.ea.User.Stats()
	us.mu.RLock()
	registered := us.TotalRegistered
	repeatUsers := us.RepeatUsers
	us.mu.RUnlock()

	// Surge
	surgeStats := rb.ea.Surge.Stats()
	surgeStats.mu.RLock()
	peakSurge := surgeStats.PeakScore
	peakZone := surgeStats.PeakZone
	surgeStats.mu.RUnlock()

	// SLA breaches
	slaBreaches := rb.ea.SLA.BreachReport(5.0)

	// Anomalies
	recentAnomalies := rb.ea.Anomaly.RecentAnomalies(5)

	// Health score computation (0–100)
	health := computeHealthScore(HealthInput{
		TotalOrders:     totalOrders,
		CompletedOrders: completed,
		FailedPayments:  failedPayments,
		TotalDebt:       debt,
		GrossRevenue:    gross,
		NoDriverRate:    safeDivide(float64(noDriver), float64(routingRequests)),
		SLABreaches:     len(slaBreaches),
		Anomalies:       len(recentAnomalies),
	})

	// Build alert summary from all subsystems
	allAlerts := []Alert{}

	cancelRate := safeDivide(float64(cancelled), float64(totalOrders)) * 100
	if cancelRate > 20 {
		allAlerts = append(allAlerts, Alert{Level: "critical", Message: fmt.Sprintf("Cancel rate %.1f%%", cancelRate)})
	}
	if debt > 50_000 {
		allAlerts = append(allAlerts, Alert{Level: "critical", Message: fmt.Sprintf("Driver debt %.0f outstanding", debt)})
	}
	if peakSurge > 2.5 {
		allAlerts = append(allAlerts, Alert{Level: "warning", Message: fmt.Sprintf("Peak surge %.2fx in zone '%s'", peakSurge, peakZone)})
	}
	for _, s := range slaBreaches {
		rate := float64(s.TotalBreaches) / float64(s.TotalObs) * 100
		allAlerts = append(allAlerts, Alert{Level: "warning", Message: fmt.Sprintf("SLA breach: %s at %.1f%%", s.Service, rate)})
	}
	for _, a := range recentAnomalies {
		allAlerts = append(allAlerts, Alert{Level: string(a.Level), Message: a.Description})
	}

	retentionRate := safeDivide(float64(repeatUsers), float64(registered)) * 100

	return ReportCard{
		ID: "executive-summary", Title: "Executive Summary", Category: "executive",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			// Operations
			"total_orders":      totalOrders,
			"completion_rate":   fmt.Sprintf("%.1f%%", safeDivide(float64(completed), float64(totalOrders))*100),
			"cancel_rate":       fmt.Sprintf("%.1f%%", cancelRate),
			"avg_fare":          fmt.Sprintf("%.2f", avgFare),
			"online_drivers":    onlineDrivers,
			"fleet_avg_rating":  fmt.Sprintf("%.2f", fleetRating),
			"driver_match_rate": fmt.Sprintf("%.1f%%", safeDivide(float64(routingRequests-noDriver), float64(routingRequests))*100),

			// Financial
			"gross_revenue":   fmt.Sprintf("%.2f", gross),
			"net_revenue":     fmt.Sprintf("%.2f", net),
			"driver_debt":     fmt.Sprintf("%.2f", debt),
			"failed_payments": failedPayments,

			// Engagement
			"registered_users":  registered,
			"retention_rate":    fmt.Sprintf("%.1f%%", retentionRate),
			"coupons_used":      couponUsed,
			"reward_pts_earned": fmt.Sprintf("%.0f", pointsEarned),

			// System health
			"health_score":     fmt.Sprintf("%d/100", health),
			"sla_breaches":     len(slaBreaches),
			"anomalies_recent": len(recentAnomalies),
			"peak_surge":       fmt.Sprintf("%.2fx @ %s", peakSurge, peakZone),
		},
		Alerts: allAlerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Health Score
// ─────────────────────────────────────────────────────────────

type HealthInput struct {
	TotalOrders     int64
	CompletedOrders int64
	FailedPayments  int64
	TotalDebt       float64
	GrossRevenue    float64
	NoDriverRate    float64 // 0..1
	SLABreaches     int
	Anomalies       int
}

// computeHealthScore returns 0–100 weighted score
func computeHealthScore(h HealthInput) int {
	score := 100.0

	// Completion rate penalty (max -30)
	cr := safeDivide(float64(h.CompletedOrders), float64(h.TotalOrders))
	score -= (1.0 - cr) * 30

	// No-driver rate penalty (max -20)
	score -= h.NoDriverRate * 20

	// Payment failures penalty (max -15): scale over 500 failures
	score -= math.Min(float64(h.FailedPayments)/500.0, 1.0) * 15

	// Debt ratio penalty (max -15): debt/revenue
	debtRatio := safeDivide(h.TotalDebt, h.GrossRevenue)
	score -= math.Min(debtRatio, 1.0) * 15

	// SLA breaches penalty (max -10): >5 breaching services = max
	score -= math.Min(float64(h.SLABreaches)/5.0, 1.0) * 10

	// Anomalies penalty (max -10): >10 anomalies = max
	score -= math.Min(float64(h.Anomalies)/10.0, 1.0) * 10

	return int(math.Max(0, math.Min(100, score)))
}

func safeDivide(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

// ═══════════════════════════════════════════════════════════════
//  Additional cross-domain query methods on EngineAdvanced
// ═══════════════════════════════════════════════════════════════

// ZoneFullReport returns a comprehensive per-zone view by combining
// SurgeAnalyzer + RoutingAnalyzer + GeoClusterAnalyzer
type ZoneReport struct {
	Zone              string
	CurrentMultiplier float64
	MatchRate         float64
	AvgMatchTimeMs    float64
	NoDriverCount     int64
	TotalRequests     int64
	DensityScore      int64 // pickup+dropoff from geo
}

func (ea *EngineAdvanced) ZoneFullReport() []ZoneReport {
	// Get routing zone stats
	rs := ea.Routing.Stats()
	rs.mu.RLock()
	zoneStats := make(map[string]*ZoneStats, len(rs.ByZone))
	for k, v := range rs.ByZone {
		cp := *v
		zoneStats[k] = &cp
	}
	rs.mu.RUnlock()

	// Get surge current
	surgeStats := ea.Surge.Stats()
	surgeStats.mu.RLock()
	surgeByZone := make(map[string]float64, len(surgeStats.CurrentSurgeByZone))
	for k, v := range surgeStats.CurrentSurgeByZone {
		surgeByZone[k] = v
	}
	surgeStats.mu.RUnlock()

	// Combine
	seen := make(map[string]struct{})
	reports := make([]ZoneReport, 0)

	for zone, z := range zoneStats {
		seen[zone] = struct{}{}
		mr := safeDivide(float64(z.SuccessMatches), float64(z.TotalRequests))
		reports = append(reports, ZoneReport{
			Zone:              zone,
			CurrentMultiplier: surgeByZone[zone],
			MatchRate:         mr * 100,
			AvgMatchTimeMs:    z.AvgMatchTimeMs,
			NoDriverCount:     z.NoDriverCount,
			TotalRequests:     z.TotalRequests,
		})
	}
	for zone, mult := range surgeByZone {
		if _, ok := seen[zone]; !ok {
			reports = append(reports, ZoneReport{Zone: zone, CurrentMultiplier: mult})
		}
	}

	sort.Slice(reports, func(i, j int) bool {
		return reports[i].TotalRequests > reports[j].TotalRequests
	})
	return reports
}

// DriverRiskReport identifies drivers with combined risk signals:
// low rating + inactivity flags + debt
type DriverRiskEntry struct {
	DriverID        string
	AvgRating       float64
	InactivityFlags int64
	TotalTrips      int64
	RiskScore       float64 // computed 0–10
	RiskLevel       string  // low | medium | high | critical
}

func (ea *EngineAdvanced) DriverRiskReport(topN int) []DriverRiskEntry {
	profiles := ea.Driver.Profiles()
	out := make([]DriverRiskEntry, 0, len(profiles))

	for _, p := range profiles {
		// Risk components
		ratingRisk := 0.0
		if p.RatingCount > 0 {
			// 5.0 = 0 risk, 1.0 = max risk
			ratingRisk = math.Max(0, (5.0-p.AvgRating)/4.0) * 4.0
		}
		inactivityRisk := math.Min(float64(p.InactivityFlags)*0.5, 3.0)
		lowTripRisk := 0.0
		if p.TotalTrips < 10 {
			lowTripRisk = 1.0 // new/inactive driver
		}

		riskScore := ratingRisk + inactivityRisk + lowTripRisk
		riskScore = math.Min(riskScore, 10.0)

		level := "low"
		switch {
		case riskScore >= 7:
			level = "critical"
		case riskScore >= 5:
			level = "high"
		case riskScore >= 3:
			level = "medium"
		}

		out = append(out, DriverRiskEntry{
			DriverID:        p.DriverID,
			AvgRating:       p.AvgRating,
			InactivityFlags: p.InactivityFlags,
			TotalTrips:      p.TotalTrips,
			RiskScore:       riskScore,
			RiskLevel:       level,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].RiskScore > out[j].RiskScore })
	if topN < len(out) {
		return out[:topN]
	}
	return out
}

// UserSegments returns RFM-style user segmentation based on order frequency & fare
// R = recency (days since last order), F = frequency, M = monetary (total fare)
type UserSegment struct {
	UserID    string
	Segment   string // champion | loyal | at_risk | lost | new
	Orders    int64
	TotalFare float64
	RFMScore  float64
}

// Note: Full RFM requires per-user fare tracking — this is the stub interface.
// Wire in a UserFareTracker (pattern below) to complete.
type UserFareTracker struct {
	mu    sync.RWMutex
	users map[string]*userFareData
}

type userFareData struct {
	UserID    string
	Orders    int64
	TotalFare float64
	LastOrder time.Time
}

func NewUserFareTracker() *UserFareTracker {
	return &UserFareTracker{users: make(map[string]*userFareData)}
}

func (t *UserFareTracker) Record(userID string, fare float64, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	d, ok := t.users[userID]
	if !ok {
		d = &userFareData{UserID: userID}
		t.users[userID] = d
	}
	d.Orders++
	d.TotalFare += fare
	if at.After(d.LastOrder) {
		d.LastOrder = at
	}
}

func (t *UserFareTracker) Segment(now time.Time) []UserSegment {
	t.mu.RLock()
	defer t.mu.RUnlock()

	out := make([]UserSegment, 0, len(t.users))
	for _, d := range t.users {
		daysSinceLast := now.Sub(d.LastOrder).Hours() / 24
		avgFare := safeDivide(d.TotalFare, float64(d.Orders))

		// Normalized scores (0..1)
		rScore := math.Max(0, 1.0-daysSinceLast/90.0)   // 90-day window
		fScore := math.Min(float64(d.Orders)/50.0, 1.0) // 50 orders = max
		mScore := math.Min(avgFare/500.0, 1.0)          // 500 fare = max

		rfm := (rScore + fScore + mScore) / 3.0 * 10.0

		segment := "new"
		switch {
		case rfm >= 8:
			segment = "champion"
		case rfm >= 6:
			segment = "loyal"
		case rfm >= 4 && daysSinceLast > 30:
			segment = "at_risk"
		case daysSinceLast > 60:
			segment = "lost"
		}

		out = append(out, UserSegment{
			UserID:    d.UserID,
			Segment:   segment,
			Orders:    d.Orders,
			TotalFare: d.TotalFare,
			RFMScore:  rfm,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].RFMScore > out[j].RFMScore })
	return out
}
