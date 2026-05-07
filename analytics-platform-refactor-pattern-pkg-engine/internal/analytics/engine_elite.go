package analytics

// engine_elite.go
//
// EngineElite embeds EngineAdvanced (11 analyzers) and adds 6 more
// for a total of 17 analyzers + 6 new elite report cards:
//
//   Card: demand_forecast      — per-zone/service Holt-Winters forecast
//   Card: fraud_intelligence   — scored fraud cases + signal breakdown
//   Card: revenue_leakage      — category breakdown + top leakage orders
//   Card: churn_radar          — driver + user churn risk heatmap + actions
//   Card: kpi_live_dashboard   — real-time sliding window KPIs
//   Card: correlation_insights — metric correlation matrix + causal chains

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
//  EngineElite — full 17-analyzer platform intelligence engine
// ═══════════════════════════════════════════════════════════════

type EngineElite struct {
	*EngineAdvanced // embeds base + advanced (11 analyzers)

	Forecast    *ForecastAnalyzer
	Fraud       *FraudAnalyzer
	Leakage     *LeakageAnalyzer
	Churn       *ChurnAnalyzer
	KPIStream   *KPIStreamAnalyzer
	Correlation *CorrelationAnalyzer

	stopElite chan struct{}
	once      sync.Once
}

func NewEngineElite() *EngineElite {
	ee := &EngineElite{
		EngineAdvanced: NewEngineAdvanced(),
		Forecast:       NewForecastAnalyzer(),
		Fraud:          NewFraudAnalyzer(),
		Leakage:        NewLeakageAnalyzer(),
		Churn:          NewChurnAnalyzer(),
		KPIStream:      NewKPIStreamAnalyzer(),
		Correlation:    NewCorrelationAnalyzer(),
		stopElite:      make(chan struct{}),
	}
	go ee.backgroundLoop()
	return ee
}

// backgroundLoop runs periodic tasks that need global state
func (ee *EngineElite) backgroundLoop() {
	gcTicker := time.NewTicker(30 * time.Second)
	corrTicker := time.NewTicker(5 * time.Minute) // warm correlation cache
	defer gcTicker.Stop()
	defer corrTicker.Stop()

	for {
		select {
		case <-gcTicker.C:
			ee.GeoCluster.Recompute(50)
		case <-corrTicker.C:
			// Pre-warm correlation cache off hot path
			ee.Correlation.CorrelationMatrix(time.Now())
		case <-ee.stopElite:
			ee.EngineAdvanced.Stop()
			return
		}
	}
}

func (ee *EngineElite) Stop() {
	ee.once.Do(func() { close(ee.stopElite) })
}

// EventHandler overrides all prior — fans out to all 17 analyzers
func (ee *EngineElite) EventHandler(ctx context.Context, ev *ingestion.ParsedEvent) error {
	type namedH struct {
		name string
		h    ingestion.EventHandler
	}
	all := []namedH{
		// Base 6
		{"trip", ee.Trip.Handle},
		{"finance", ee.Finance.Handle},
		{"coupon", ee.Coupon.Handle},
		{"driver", ee.Driver.Handle},
		{"routing", ee.Routing.Handle},
		{"user", ee.User.Handle},
		// Advanced 5
		{"surge", ee.Surge.Handle},
		{"anomaly", ee.Anomaly.Handle},
		{"cohort", ee.Cohort.Handle},
		{"geo", ee.GeoCluster.Handle},
		{"sla", ee.SLA.Handle},
		// Elite 6
		{"forecast", ee.Forecast.Handle},
		{"fraud", ee.Fraud.Handle},
		{"leakage", ee.Leakage.Handle},
		{"churn", ee.Churn.Handle},
		{"kpi", ee.KPIStream.Handle},
		{"correlation", ee.Correlation.Handle},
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

	// Cross-analyzer side-effects after primary handlers finish
	var errs []string
	for i := 0; i < len(all); i++ {
		if r := <-ch; r.err != nil {
			errs = append(errs, fmt.Sprintf("[%s] %v", r.name, r.err))
		}
	}

	// KPI stream: mirror fraud + leakage counts
	now := ev.Raw.OccurredAt
	fraudCount := int64(len(ee.Fraud.RecentCases(1, 0.0)))
	if fraudCount > 0 {
		ee.KPIStream.RecordFraudCase(now)
	}

	if len(errs) > 0 {
		return fmt.Errorf("elite handler errors: %v", errs)
	}
	return nil
}

// ═══════════════════════════════════════════════════════════════
//  ReportBuilderElite
// ═══════════════════════════════════════════════════════════════

type ReportBuilderElite struct {
	*ReportBuilderAdvanced
	ee *EngineElite
}

func NewReportBuilderElite(ee *EngineElite) *ReportBuilderElite {
	return &ReportBuilderElite{
		ReportBuilderAdvanced: NewReportBuilderAdvanced(ee.EngineAdvanced),
		ee:                    ee,
	}
}

// BuildAll returns all 18 cards (12 base + 6 advanced + 6 elite) + updated executive summary
func (rb *ReportBuilderElite) BuildAll() []ReportCard {
	base := rb.ReportBuilderAdvanced.BuildAll()
	now := time.Now()
	elite := []ReportCard{
		rb.forecastCard(now),
		rb.fraudCard(now),
		rb.leakageCard(now),
		rb.churnRadarCard(now),
		rb.kpiDashboardCard(now),
		rb.correlationCard(now),
	}
	return append(base, elite...)
}

// ─────────────────────────────────────────────────────────────
//  Card: Demand Forecast
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderElite) forecastCard(now time.Time) ReportCard {
	fa := rb.ee.Forecast
	gPts, gLo, gHi := fa.GlobalForecast(12)
	volatile := fa.TopVolatileSeries(5)

	// Build hour labels for next 12h
	hourLabels := make([]string, 12)
	for i := 0; i < 12; i++ {
		hourLabels[i] = now.Add(time.Duration(i+1) * time.Hour).Format("15:04")
	}

	charts := []ChartData{{
		Type:   "line",
		Title:  "Platform-Wide Demand Forecast (Next 12h)",
		Labels: hourLabels,
		Series: []ChartSeries{
			{Name: "Forecast", Values: gPts},
			{Name: "Lower 95%", Values: gLo},
			{Name: "Upper 95%", Values: gHi},
		},
	}}

	// Top volatile series table
	volatileRows := make([][]string, len(volatile))
	for i, s := range volatile {
		forecastStr := "—"
		if len(s.LastForecast) > 0 {
			forecastStr = fmt.Sprintf("%.1f", s.LastForecast[0])
		}
		volatileRows[i] = []string{
			s.Zone, s.ServiceType,
			fmt.Sprintf("%.2f", s.hw.residualStd),
			forecastStr,
			s.UpdatedAt.Format("15:04:05"),
		}
	}

	alerts := []Alert{}
	// Detect if forecast drops sharply (>30% drop in next 2h)
	if len(gPts) >= 2 && gPts[0] > 0 {
		drop := (gPts[0] - gPts[1]) / gPts[0]
		if drop > 0.3 {
			alerts = append(alerts, Alert{Level: "warning",
				Message: fmt.Sprintf("Demand forecast drops %.0f%% in next 2h", drop*100)})
		}
	}
	if len(gPts) > 0 {
		maxForecast := gPts[0]
		for _, v := range gPts {
			if v > maxForecast {
				maxForecast = v
			}
		}
		if maxForecast > 500 {
			alerts = append(alerts, Alert{Level: "info",
				Message: fmt.Sprintf("Peak demand forecast: %.0f orders — ensure driver supply ready", maxForecast)})
		}
	}

	return ReportCard{
		ID: "demand-forecast", Title: "Demand Forecast (Holt-Winters)", Category: "forecast",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"model":            "Holt-Winters Double Exponential Smoothing",
			"forecast_horizon": "12 hours",
			"series_tracked":   len(fa.series),
		},
		Charts: charts,
		Tables: []TableData{{
			Title:   "Most Volatile Series (Hardest to Predict)",
			Headers: []string{"Zone", "Service", "Residual StdDev", "Next-Hour Forecast", "Updated"},
			Rows:    volatileRows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Fraud Intelligence
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderElite) fraudCard(now time.Time) ReportCard {
	fa := rb.ee.Fraud
	cases := fa.RecentCases(100, 0.0)
	breakdown := fa.SignalBreakdown()

	crit, high, med, low := 0, 0, 0, 0
	for _, c := range cases {
		switch c.RiskLevel {
		case "critical":
			crit++
		case "high":
			high++
		case "medium":
			med++
		default:
			low++
		}
	}

	// Top cases table
	caseRows := make([][]string, 0, len(cases))
	for _, c := range cases[:min(20, len(cases))] {
		sigs := make([]string, len(c.Signals))
		for i, s := range c.Signals {
			sigs[i] = string(s)
		}
		caseRows = append(caseRows, []string{
			c.CaseID,
			c.EntityType,
			c.EntityID,
			c.RiskLevel,
			fmt.Sprintf("%.2f", c.FraudScore),
			fmt.Sprintf("%v", sigs),
			c.DetectedAt.Format("2006-01-02 15:04:05"),
		})
	}

	// Signal breakdown chart
	sigLabels := make([]string, 0, len(breakdown))
	sigVals := make([]float64, 0, len(breakdown))
	for sig, cnt := range breakdown {
		sigLabels = append(sigLabels, string(sig))
		sigVals = append(sigVals, float64(cnt))
	}
	// Sort by count
	type sv struct {
		l string
		v float64
	}
	svs := make([]sv, len(sigLabels))
	for i := range sigLabels {
		svs[i] = sv{sigLabels[i], sigVals[i]}
	}
	sort.Slice(svs, func(i, j int) bool { return svs[i].v > svs[j].v })
	for i, s := range svs {
		sigLabels[i], sigVals[i] = s.l, s.v
	}

	alerts := []Alert{}
	if crit > 0 {
		alerts = append(alerts, Alert{Level: "critical",
			Message: fmt.Sprintf("%d critical fraud cases — immediate review required", crit)})
	}
	if high > 10 {
		alerts = append(alerts, Alert{Level: "warning",
			Message: fmt.Sprintf("%d high-risk fraud cases in recent feed", high)})
	}

	return ReportCard{
		ID: "fraud-intelligence", Title: "Fraud Intelligence", Category: "fraud",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_cases":    len(cases),
			"critical":       crit,
			"high":           high,
			"medium":         med,
			"low":            low,
			"signals_active": len(breakdown),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Fraud Signal Breakdown",
			Labels: sigLabels,
			Series: []ChartSeries{{Name: "Cases", Values: sigVals}},
		}},
		Tables: []TableData{{
			Title:   "Recent Fraud Cases",
			Headers: []string{"Case ID", "Type", "Entity", "Risk", "Score", "Signals", "Detected"},
			Rows:    caseRows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Revenue Leakage
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderElite) leakageCard(now time.Time) ReportCard {
	la := rb.ee.Leakage
	la.mu.Lock()
	totalByCategory := make(map[LeakageCategory]float64)
	countByCategory := make(map[LeakageCategory]int64)
	for k, v := range la.TotalLeakedByCategory {
		totalByCategory[k] = v
	}
	for k, v := range la.CountByCategory {
		countByCategory[k] = v
	}
	la.mu.Unlock()

	total := la.TotalLeakage()
	topOrders := la.TopLeakageOrders(20)

	// Category breakdown chart
	catLabels := make([]string, 0)
	catAmounts := make([]float64, 0)
	catCounts := make([]float64, 0)
	for cat, amt := range totalByCategory {
		catLabels = append(catLabels, string(cat))
		catAmounts = append(catAmounts, amt)
		catCounts = append(catCounts, float64(countByCategory[cat]))
	}

	// Sort by amount desc
	type lv struct {
		l    string
		a, c float64
	}
	lvs := make([]lv, len(catLabels))
	for i := range catLabels {
		lvs[i] = lv{catLabels[i], catAmounts[i], catCounts[i]}
	}
	sort.Slice(lvs, func(i, j int) bool { return lvs[i].a > lvs[j].a })
	for i, v := range lvs {
		catLabels[i], catAmounts[i], catCounts[i] = v.l, v.a, v.c
	}

	// Top leakage events table
	leakRows := make([][]string, len(topOrders))
	for i, ev := range topOrders {
		leakRows[i] = []string{
			string(ev.Category),
			ev.OrderID,
			ev.UserID,
			fmt.Sprintf("%.2f", ev.Amount),
			ev.Evidence,
			ev.DetectedAt.Format("2006-01-02 15:04"),
		}
	}

	alerts := []Alert{}
	if total > 10_000 {
		alerts = append(alerts, Alert{Level: "critical",
			Message: fmt.Sprintf("Total revenue leakage %.2f exceeds threshold", total)})
	}
	if cnt := countByCategory[LeakDiscountAbuse]; cnt > 50 {
		alerts = append(alerts, Alert{Level: "warning",
			Message: fmt.Sprintf("%d discount abuse cases detected", cnt)})
	}

	return ReportCard{
		ID: "revenue-leakage", Title: "Revenue Leakage Analysis", Category: "finance",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_leakage":      fmt.Sprintf("%.2f", total),
			"categories_flagged": len(totalByCategory),
			"total_events":       len(la.Events),
		},
		Charts: []ChartData{
			{
				Type: "bar", Title: "Leakage Amount by Category",
				Labels: catLabels,
				Series: []ChartSeries{
					{Name: "Amount", Values: catAmounts},
					{Name: "Cases", Values: catCounts},
				},
			},
		},
		Tables: []TableData{{
			Title:   "Top Leakage Events",
			Headers: []string{"Category", "Order ID", "User", "Amount", "Evidence", "Time"},
			Rows:    leakRows,
		}},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Churn Radar
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderElite) churnRadarCard(now time.Time) ReportCard {
	ca := rb.ee.Churn
	summary := ca.Summary(now)

	atRiskDrivers := ca.AtRisk(now, 0.55, "driver")
	atRiskUsers := ca.AtRisk(now, 0.55, "user")

	toRows := func(entries []ChurnEntry) [][]string {
		n := min(20, len(entries))
		rows := make([][]string, n)
		for i := 0; i < n; i++ {
			e := entries[i]
			rows[i] = []string{
				e.EntityID,
				fmt.Sprintf("%.2f", e.ChurnScore),
				string(e.Risk),
				fmt.Sprintf("%.1fd", e.DaysSilent),
				e.RecommendedAction,
				fmt.Sprintf("%v", e.Signals),
			}
		}
		return rows
	}

	// Risk distribution chart
	riskLevels := []string{"low", "medium", "high", "critical"}
	driverVals := make([]float64, 4)
	userVals := make([]float64, 4)
	for i, r := range []ChurnRisk{ChurnLow, ChurnMedium, ChurnHigh, ChurnCritical} {
		driverVals[i] = float64(summary["driver"][r])
		userVals[i] = float64(summary["user"][r])
	}

	alerts := []Alert{}
	critDrivers := int(summary["driver"][ChurnCritical])
	critUsers := int(summary["user"][ChurnCritical])
	if critDrivers > 5 {
		alerts = append(alerts, Alert{Level: "critical",
			Message: fmt.Sprintf("%d drivers at critical churn risk — supply risk imminent", critDrivers)})
	}
	if critUsers > 20 {
		alerts = append(alerts, Alert{Level: "warning",
			Message: fmt.Sprintf("%d users at critical churn risk — retention campaign needed", critUsers)})
	}

	return ReportCard{
		ID: "churn-radar", Title: "Churn Radar", Category: "churn",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"at_risk_drivers":  len(atRiskDrivers),
			"at_risk_users":    len(atRiskUsers),
			"critical_drivers": critDrivers,
			"critical_users":   critUsers,
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Churn Risk Distribution",
			Labels: riskLevels,
			Series: []ChartSeries{
				{Name: "Drivers", Values: driverVals},
				{Name: "Users", Values: userVals},
			},
		}},
		Tables: []TableData{
			{
				Title:   "High-Risk Drivers",
				Headers: []string{"Driver ID", "Score", "Risk", "Silent", "Action", "Signals"},
				Rows:    toRows(atRiskDrivers),
			},
			{
				Title:   "High-Risk Users",
				Headers: []string{"User ID", "Score", "Risk", "Silent", "Action", "Signals"},
				Rows:    toRows(atRiskUsers),
			},
		},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: KPI Live Dashboard
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderElite) kpiDashboardCard(now time.Time) ReportCard {
	ks := rb.ee.KPIStream
	dashboard5m := ks.LiveDashboard("5m", now)
	dashboard1h := ks.LiveDashboard("1h", now)

	toRows := func(results []KPIWindowResult) [][]string {
		rows := make([][]string, len(results))
		for i, r := range results {
			deltaStr := fmt.Sprintf("%+.1f%%", r.DeltaPct)
			alertStr := r.Alert
			rows[i] = []string{
				string(r.MetricID),
				fmt.Sprintf("%.2f", r.Sum),
				fmt.Sprintf("%d", r.Count),
				fmt.Sprintf("%.2f", r.Avg),
				deltaStr,
				r.TrendDir,
				fmt.Sprintf("%.2f/min", r.RatePerMin),
				alertStr,
			}
		}
		return rows
	}

	// Collect all alerts from KPI results
	alerts := []Alert{}
	all5m := ks.Snapshot(now)
	for _, results := range all5m {
		for _, r := range results {
			if r.Alert != "" {
				level := "warning"
				if math.Abs(r.DeltaPct) > 50 {
					level = "critical"
				}
				alerts = append(alerts, Alert{Level: level, Message: r.Alert})
			}
		}
	}

	// Revenue trend from 1h window
	rev1h := KPIWindowResult{}
	for _, r := range dashboard1h {
		if r.MetricID == KPIRevenue {
			rev1h = r
			break
		}
	}

	return ReportCard{
		ID: "kpi-live-dashboard", Title: "KPI Live Dashboard", Category: "kpi",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"windows":          []string{"1m", "5m", "15m", "1h", "24h"},
			"metrics_tracked":  len(ks.streams),
			"revenue_1h":       fmt.Sprintf("%.2f", rev1h.Sum),
			"revenue_trend_1h": rev1h.TrendDir,
		},
		Tables: []TableData{
			{
				Title:   "KPI — 5-Minute Window",
				Headers: []string{"Metric", "Sum", "Count", "Avg", "Delta%", "Trend", "Rate/min", "Alert"},
				Rows:    toRows(dashboard5m),
			},
			{
				Title:   "KPI — 1-Hour Window",
				Headers: []string{"Metric", "Sum", "Count", "Avg", "Delta%", "Trend", "Rate/min", "Alert"},
				Rows:    toRows(dashboard1h),
			},
		},
		Alerts: alerts,
	}
}

// ─────────────────────────────────────────────────────────────
//  Card: Correlation Insights
// ─────────────────────────────────────────────────────────────

func (rb *ReportBuilderElite) correlationCard(now time.Time) ReportCard {
	ca := rb.ee.Correlation
	matrix := ca.CorrelationMatrix(now)
	chains := ca.TopCausalChains(10)
	cancelLeaders := ca.LeadingIndicators("orders_cancelled", 5, now)

	// Correlation table (top 15)
	corrRows := make([][]string, 0, len(matrix))
	for _, r := range matrix[:min(15, len(matrix))] {
		lagStr := "concurrent"
		if r.LagHours > 0 {
			lagStr = fmt.Sprintf("%dh lead", r.LagHours)
		}
		corrRows = append(corrRows, []string{
			r.SeriesA, r.SeriesB,
			fmt.Sprintf("%.3f", r.PearsonR),
			r.Strength,
			r.Direction,
			lagStr,
		})
	}

	// Causal chain table
	chainRows := make([][]string, 0, len(chains))
	for _, ch := range chains[:min(15, len(chains))] {
		for _, step := range ch.Steps {
			chainRows = append(chainRows, []string{
				string(step.EventType),
				string(step.FollowedBy),
				fmt.Sprintf("%d", step.Count),
				fmt.Sprintf("%.0f ms", step.AvgLagMs),
				fmt.Sprintf("%.2f", ch.Confidence),
			})
		}
	}

	// Leading indicators for cancel rate
	leaderRows := make([][]string, 0, len(cancelLeaders))
	for _, r := range cancelLeaders {
		other := r.SeriesA
		if other == "orders_cancelled" {
			other = r.SeriesB
		}
		leaderRows = append(leaderRows, []string{
			other,
			fmt.Sprintf("%.3f", r.PearsonR),
			fmt.Sprintf("%dh", r.LagHours),
			r.Strength,
			r.Interpretation,
		})
	}

	alerts := []Alert{}
	for _, r := range matrix[:min(5, len(matrix))] {
		if r.Strength == "very_strong" && r.LagHours > 0 {
			alerts = append(alerts, Alert{Level: "info",
				Message: fmt.Sprintf("Leading indicator: %s", r.Interpretation)})
		}
	}

	return ReportCard{
		ID: "correlation-insights", Title: "Cross-Metric Correlation & Causal Chains", Category: "correlation",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"series_analyzed": len(ca.series),
			"correlations":    len(matrix),
			"causal_chains":   len(chains),
			"model":           "Pearson r + lag correlation (0–6h)",
		},
		Tables: []TableData{
			{
				Title:   "Correlation Matrix (Top 15)",
				Headers: []string{"Series A", "Series B", "Pearson r", "Strength", "Direction", "Lag"},
				Rows:    corrRows,
			},
			{
				Title:   "Leading Indicators for Cancel Rate",
				Headers: []string{"Predictor", "r", "Lead Time", "Strength", "Interpretation"},
				Rows:    leaderRows,
			},
			{
				Title:   "Top Causal Event Chains",
				Headers: []string{"From Event", "→ To Event", "Count", "Avg Lag", "Confidence"},
				Rows:    chainRows,
			},
		},
		Alerts: alerts,
	}
}

// ═══════════════════════════════════════════════════════════════
//  Additional cross-domain power queries on EngineElite
// ═══════════════════════════════════════════════════════════════

// OperationalRiskMatrix combines churn + fraud + leakage + SLA into one matrix
type RiskDimension struct {
	Dimension string
	Score     float64 // 0–10
	Level     string  // green | yellow | orange | red
	Detail    string
}

func (ee *EngineElite) OperationalRiskMatrix(now time.Time) []RiskDimension {
	dims := []RiskDimension{}

	// 1. Supply risk (driver churn)
	churnSummary := ee.Churn.Summary(now)
	critDrivers := float64(churnSummary["driver"][ChurnCritical])
	highDrivers := float64(churnSummary["driver"][ChurnHigh])
	supplyScore := math.Min((critDrivers*2+highDrivers)/50.0, 1.0) * 10
	dims = append(dims, RiskDimension{
		Dimension: "supply_risk",
		Score:     supplyScore,
		Level:     riskLevel(supplyScore),
		Detail:    fmt.Sprintf("%.0f critical + %.0f high churn-risk drivers", critDrivers, highDrivers),
	})

	// 2. Fraud risk
	fraudCases := ee.Fraud.RecentCases(1000, 0.5)
	fraudScore := math.Min(float64(len(fraudCases))/100.0, 1.0) * 10
	dims = append(dims, RiskDimension{
		Dimension: "fraud_risk",
		Score:     fraudScore,
		Level:     riskLevel(fraudScore),
		Detail:    fmt.Sprintf("%d high-confidence fraud cases", len(fraudCases)),
	})

	// 3. Revenue leakage risk
	leakage := ee.Leakage.TotalLeakage()
	ee.Finance.Snapshot().mu.RLock()
	gross := ee.Finance.Snapshot().GrossRevenue
	ee.Finance.Snapshot().mu.RUnlock()
	leakRate := safeDivide(leakage, gross)
	leakScore := math.Min(leakRate*100, 10.0)
	dims = append(dims, RiskDimension{
		Dimension: "leakage_risk",
		Score:     leakScore,
		Level:     riskLevel(leakScore),
		Detail:    fmt.Sprintf("%.2f leakage (%.1f%% of revenue)", leakage, leakRate*100),
	})

	// 4. SLA risk
	slaBreaches := ee.SLA.BreachReport(5.0)
	slaScore := math.Min(float64(len(slaBreaches))/5.0, 1.0) * 10
	dims = append(dims, RiskDimension{
		Dimension: "sla_risk",
		Score:     slaScore,
		Level:     riskLevel(slaScore),
		Detail:    fmt.Sprintf("%d services breaching SLA budget", len(slaBreaches)),
	})

	// 5. Demand predictability risk (forecast residual)
	volatile := ee.Forecast.TopVolatileSeries(1)
	forecastScore := 0.0
	if len(volatile) > 0 {
		forecastScore = math.Min(volatile[0].hw.residualStd/50.0, 1.0) * 10
	}
	dims = append(dims, RiskDimension{
		Dimension: "forecast_uncertainty",
		Score:     forecastScore,
		Level:     riskLevel(forecastScore),
		Detail: fmt.Sprintf("highest series residual stddev: %.2f", func() float64 {
			if len(volatile) > 0 {
				return volatile[0].hw.residualStd
			}
			return 0
		}()),
	})

	sort.Slice(dims, func(i, j int) bool { return dims[i].Score > dims[j].Score })
	return dims
}

func riskLevel(score float64) string {
	switch {
	case score >= 7:
		return "red"
	case score >= 4:
		return "orange"
	case score >= 2:
		return "yellow"
	default:
		return "green"
	}
}

// ForecastVsActualReport compares last 24h actual vs what was forecasted
// Useful for model accuracy tracking
type FVAPoint struct {
	HourBucket string
	Zone       string
	Actual     float64
	Forecasted float64
	Error      float64 // actual - forecasted
	MAPE       float64 // mean absolute percentage error
}

func (ee *EngineElite) ForecastAccuracyReport() []FVAPoint {
	ee.Forecast.mu.RLock()
	defer ee.Forecast.mu.RUnlock()

	out := make([]FVAPoint, 0)
	for _, fs := range ee.Forecast.series {
		for bucket, actual := range fs.observations {
			if len(fs.hw.residuals) == 0 {
				continue
			}
			// The latest residual is actual - last_predicted
			// We approximate forecasted = actual - last_residual
			lastResidual := fs.hw.residuals[len(fs.hw.residuals)-1]
			forecasted := actual - lastResidual
			mape := 0.0
			if actual > 0 {
				mape = math.Abs(lastResidual) / actual * 100
			}
			out = append(out, FVAPoint{
				HourBucket: bucket,
				Zone:       fs.Zone,
				Actual:     actual,
				Forecasted: forecasted,
				Error:      lastResidual,
				MAPE:       mape,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAPE > out[j].MAPE })
	return out
}

// helper
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
