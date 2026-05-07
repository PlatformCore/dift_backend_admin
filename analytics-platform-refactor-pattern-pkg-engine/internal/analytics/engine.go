package analytics

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"analytics/internal/ingestion"
)

// ─────────────────────────────────────────────
//  Engine — single entry point, fan-out to analyzers
// ─────────────────────────────────────────────

type Engine struct {
	Trip    *TripAnalyzer
	Finance *FinancialAnalyzer
	Coupon  *CouponAnalyzer
	Driver  *DriverAnalyzer
	Routing *RoutingAnalyzer
	User    *UserAnalyzer

	mu        sync.RWMutex
	startedAt time.Time
}

func NewEngine() *Engine {
	return &Engine{
		Trip:      NewTripAnalyzer(),
		Finance:   NewFinancialAnalyzer(),
		Coupon:    NewCouponAnalyzer(),
		Driver:    NewDriverAnalyzer(),
		Routing:   NewRoutingAnalyzer(),
		User:      NewUserAnalyzer(),
		startedAt: time.Now(),
	}
}

// EventHandler satisfies ingestion.EventHandler — register this with Pipeline
func (e *Engine) EventHandler(ctx context.Context, ev *ingestion.ParsedEvent) error {
	// Fan-out concurrently — each analyzer is independently safe
	var wg sync.WaitGroup
	analyzers := []ingestion.EventHandler{
		e.Trip.Handle,
		e.Finance.Handle,
		e.Coupon.Handle,
		e.Driver.Handle,
		e.Routing.Handle,
		e.User.Handle,
	}

	errs := make([]error, len(analyzers))
	for i, h := range analyzers {
		wg.Add(1)
		go func(idx int, handler ingestion.EventHandler) {
			defer wg.Done()
			errs[idx] = handler(ctx, ev)
		}(i, h)
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return err // return first; caller logs individually
		}
	}
	return nil
}

// ─────────────────────────────────────────────
//  Report Cards — what the dashboard / API serves
// ─────────────────────────────────────────────

// ReportCard is a generic card shown in the UI
type ReportCard struct {
	ID          string                 `json:"id"`
	Title       string                 `json:"title"`
	Category    string                 `json:"category"`
	GeneratedAt time.Time              `json:"generated_at"`
	Summary     map[string]interface{} `json:"summary"`
	Charts      []ChartData            `json:"charts,omitempty"`
	Tables      []TableData            `json:"tables,omitempty"`
	Alerts      []Alert                `json:"alerts,omitempty"`
}

type ChartData struct {
	Type   string        `json:"type"` // bar | line | pie | heatmap
	Title  string        `json:"title"`
	Labels []string      `json:"labels"`
	Series []ChartSeries `json:"series"`
}

type ChartSeries struct {
	Name   string    `json:"name"`
	Values []float64 `json:"values"`
}

type TableData struct {
	Title   string     `json:"title"`
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

type Alert struct {
	Level   string `json:"level"` // info | warning | critical
	Message string `json:"message"`
}

// ─────────────────────────────────────────────
//  Report Builder
// ─────────────────────────────────────────────

type ReportBuilder struct {
	engine *Engine
}

func NewReportBuilder(e *Engine) *ReportBuilder {
	return &ReportBuilder{engine: e}
}

// BuildAll returns all report cards — called by HTTP handler
func (rb *ReportBuilder) BuildAll() []ReportCard {
	now := time.Now()
	return []ReportCard{
		rb.tripOverviewCard(now),
		rb.tripHeatmapCard(now),
		rb.topRoutesCard(now),
		rb.financialOverviewCard(now),
		rb.paymentMethodCard(now),
		rb.driverDebtCard(now),
		rb.couponUsageCard(now),
		rb.rewardPointsCard(now),
		rb.driverPerformanceCard(now),
		rb.routingEfficiencyCard(now),
		rb.userBehaviorCard(now),
		rb.serviceTypeCard(now),
	}
}

// BuildByCategory filters cards
func (rb *ReportBuilder) BuildByCategory(category string) []ReportCard {
	all := rb.BuildAll()
	out := make([]ReportCard, 0)
	for _, c := range all {
		if c.Category == category {
			out = append(out, c)
		}
	}
	return out
}

// ─────────────────────────────────────────────
//  Individual Card Builders
// ─────────────────────────────────────────────

func (rb *ReportBuilder) tripOverviewCard(now time.Time) ReportCard {
	s := rb.engine.Trip.Overall()
	s.mu.RLock()
	defer s.mu.RUnlock()

	completionRate := 0.0
	if s.TotalOrders > 0 {
		completionRate = float64(s.CompletedOrders) / float64(s.TotalOrders) * 100
	}
	cancelRate := 0.0
	if s.TotalOrders > 0 {
		cancelRate = float64(s.CancelledOrders) / float64(s.TotalOrders) * 100
	}

	alerts := []Alert{}
	if cancelRate > 20 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("Cancel rate %.1f%% exceeds 20%% threshold", cancelRate)})
	}
	if completionRate < 70 {
		alerts = append(alerts, Alert{Level: "critical", Message: fmt.Sprintf("Completion rate %.1f%% is critically low", completionRate)})
	}

	return ReportCard{
		ID: "trip-overview", Title: "Trip Overview", Category: "trip",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_orders":      s.TotalOrders,
			"completed":         s.CompletedOrders,
			"cancelled":         s.CancelledOrders,
			"completion_rate":   fmt.Sprintf("%.1f%%", completionRate),
			"cancel_rate":       fmt.Sprintf("%.1f%%", cancelRate),
			"avg_fare":          fmt.Sprintf("%.2f", s.AvgFare),
			"avg_distance_km":   fmt.Sprintf("%.2f", s.AvgDistanceKM),
			"avg_duration_min":  fmt.Sprintf("%.1f", s.AvgDurationMin),
			"total_distance_km": fmt.Sprintf("%.0f", s.TotalDistanceKM),
		},
		Alerts: alerts,
	}
}

func (rb *ReportBuilder) tripHeatmapCard(now time.Time) ReportCard {
	s := rb.engine.Trip.Overall()
	s.mu.RLock()
	defer s.mu.RUnlock()

	labels := make([]string, 24)
	vals := make([]float64, 24)
	for i := 0; i < 24; i++ {
		labels[i] = fmt.Sprintf("%02d:00", i)
		vals[i] = float64(s.ByHour[i])
	}

	// Peak hours detection
	maxVal := 0.0
	peakHour := 0
	for i, v := range vals {
		if v > maxVal {
			maxVal = v
			peakHour = i
		}
	}

	return ReportCard{
		ID: "trip-heatmap", Title: "Trip Demand by Hour", Category: "trip",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"peak_hour":       fmt.Sprintf("%02d:00-%02d:00", peakHour, peakHour+1),
			"peak_trip_count": int64(maxVal),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Orders per Hour",
			Labels: labels,
			Series: []ChartSeries{{Name: "Orders", Values: vals}},
		}},
	}
}

func (rb *ReportBuilder) topRoutesCard(now time.Time) ReportCard {
	s := rb.engine.Trip.Overall()
	s.mu.RLock()
	topDests := TopN(s.TopDestinations, 10)
	topOrigins := TopN(s.TopOrigins, 10)
	topRoutes := TopN(s.TopRoutePairs, 10)
	s.mu.RUnlock()

	toRows := func(kvs []KV) [][]string {
		rows := make([][]string, len(kvs))
		for i, kv := range kvs {
			rows[i] = []string{fmt.Sprintf("%d", i+1), kv.Key, fmt.Sprintf("%d", kv.Val)}
		}
		return rows
	}

	return ReportCard{
		ID: "top-routes", Title: "Top Routes & Destinations", Category: "trip",
		GeneratedAt: now,
		Tables: []TableData{
			{Title: "Top Destinations", Headers: []string{"#", "Location", "Trips"}, Rows: toRows(topDests)},
			{Title: "Top Origins", Headers: []string{"#", "Location", "Trips"}, Rows: toRows(topOrigins)},
			{Title: "Top Route Pairs", Headers: []string{"#", "Route", "Trips"}, Rows: toRows(topRoutes)},
		},
	}
}

func (rb *ReportBuilder) financialOverviewCard(now time.Time) ReportCard {
	s := rb.engine.Finance.Snapshot()
	s.mu.RLock()
	defer s.mu.RUnlock()

	alerts := []Alert{}
	if s.TotalDriverDebt > 100_000 {
		alerts = append(alerts, Alert{Level: "critical", Message: fmt.Sprintf("Total driver debt %.0f exceeds 100,000", s.TotalDriverDebt)})
	}
	if s.FailedPayments > 100 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("%d failed payments detected", s.FailedPayments)})
	}

	// Revenue trend chart
	keys := make([]string, 0, len(s.RevenueTrend))
	for k := range s.RevenueTrend {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	trendVals := make([]float64, len(keys))
	for i, k := range keys {
		trendVals[i] = s.RevenueTrend[k]
	}

	return ReportCard{
		ID: "financial-overview", Title: "Financial Overview", Category: "finance",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"gross_revenue":    fmt.Sprintf("%.2f", s.GrossRevenue),
			"net_revenue":      fmt.Sprintf("%.2f", s.NetRevenue),
			"total_commission": fmt.Sprintf("%.2f", s.TotalCommission),
			"commission_rate":  fmt.Sprintf("%.1f%%", s.CommissionRate),
			"total_refunds":    fmt.Sprintf("%.2f", s.TotalRefunds),
			"refund_count":     s.RefundCount,
			"failed_payments":  s.FailedPayments,
			"total_discount":   fmt.Sprintf("%.2f", s.TotalDiscount),
			"total_debt":       fmt.Sprintf("%.2f", s.TotalDriverDebt),
			"total_settled":    fmt.Sprintf("%.2f", s.TotalSettled),
		},
		Charts: []ChartData{{
			Type: "line", Title: "Daily Revenue Trend",
			Labels: keys,
			Series: []ChartSeries{{Name: "Revenue", Values: trendVals}},
		}},
		Alerts: alerts,
	}
}

func (rb *ReportBuilder) paymentMethodCard(now time.Time) ReportCard {
	s := rb.engine.Finance.Snapshot()
	s.mu.RLock()
	defer s.mu.RUnlock()

	labels := make([]string, 0, len(s.ByMethod))
	vals := make([]float64, 0, len(s.ByMethod))
	for m, v := range s.ByMethod {
		labels = append(labels, m)
		vals = append(vals, v)
	}

	// Failure reasons table
	failKVs := make([]KV, 0)
	for k, v := range s.FailureReasons {
		failKVs = append(failKVs, KV{Key: k, Val: v})
	}
	sort.Slice(failKVs, func(i, j int) bool { return failKVs[i].Val > failKVs[j].Val })
	failRows := make([][]string, len(failKVs))
	for i, kv := range failKVs {
		failRows[i] = []string{kv.Key, fmt.Sprintf("%d", kv.Val)}
	}

	return ReportCard{
		ID: "payment-methods", Title: "Payment Methods & Failures", Category: "finance",
		GeneratedAt: now,
		Charts: []ChartData{{
			Type: "pie", Title: "Revenue by Payment Method",
			Labels: labels,
			Series: []ChartSeries{{Name: "Amount", Values: vals}},
		}},
		Tables: []TableData{{
			Title: "Payment Failure Reasons", Headers: []string{"Reason", "Count"}, Rows: failRows,
		}},
	}
}

func (rb *ReportBuilder) driverDebtCard(now time.Time) ReportCard {
	s := rb.engine.Finance.Snapshot()
	s.mu.RLock()
	defer s.mu.RUnlock()

	return ReportCard{
		ID: "driver-debt", Title: "Driver Debt & Settlement", Category: "finance",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_outstanding_debt": fmt.Sprintf("%.2f", s.TotalDriverDebt),
			"active_debt_drivers":    s.ActiveDebtDrivers,
			"total_settled":          fmt.Sprintf("%.2f", s.TotalSettled),
		},
	}
}

func (rb *ReportBuilder) couponUsageCard(now time.Time) ReportCard {
	s := rb.engine.Coupon.Stats()
	s.mu.RLock()
	defer s.mu.RUnlock()

	claimToUseRate := 0.0
	if s.TotalClaimed > 0 {
		claimToUseRate = float64(s.TotalUsed) / float64(s.TotalClaimed) * 100
	}
	expireRate := 0.0
	if s.TotalClaimed > 0 {
		expireRate = float64(s.TotalExpired) / float64(s.TotalClaimed) * 100
	}

	topCoupons := TopN(s.TopCoupons, 10)
	rows := make([][]string, len(topCoupons))
	for i, kv := range topCoupons {
		rows[i] = []string{fmt.Sprintf("%d", i+1), kv.Key, fmt.Sprintf("%d", kv.Val)}
	}

	return ReportCard{
		ID: "coupon-usage", Title: "Coupon & Promotion Usage", Category: "coupon",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_created":     s.TotalCouponsCreated,
			"total_claimed":     s.TotalClaimed,
			"total_used":        s.TotalUsed,
			"total_expired":     s.TotalExpired,
			"claim_to_use_rate": fmt.Sprintf("%.1f%%", claimToUseRate),
			"expire_rate":       fmt.Sprintf("%.1f%%", expireRate),
			"total_discount":    fmt.Sprintf("%.2f", s.TotalDiscountGiven),
			"avg_discount":      fmt.Sprintf("%.2f", s.AvgDiscountPerUse),
			"active_promos":     s.ActivePromos,
		},
		Tables: []TableData{{
			Title: "Top Coupons Used", Headers: []string{"#", "Code", "Uses"}, Rows: rows,
		}},
	}
}

func (rb *ReportBuilder) rewardPointsCard(now time.Time) ReportCard {
	s := rb.engine.Coupon.Stats()
	s.mu.RLock()
	defer s.mu.RUnlock()

	redeemRate := 0.0
	if s.TotalPointsEarned > 0 {
		redeemRate = s.TotalPointsRedeemed / s.TotalPointsEarned * 100
	}

	tierRows := make([][]string, 0)
	for k, v := range s.TierUpgrades {
		tierRows = append(tierRows, []string{k, fmt.Sprintf("%d", v)})
	}

	return ReportCard{
		ID: "reward-points", Title: "Reward Points & Tier Upgrades", Category: "coupon",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_earned":   fmt.Sprintf("%.0f", s.TotalPointsEarned),
			"total_redeemed": fmt.Sprintf("%.0f", s.TotalPointsRedeemed),
			"redeem_rate":    fmt.Sprintf("%.1f%%", redeemRate),
			"burn_balance":   fmt.Sprintf("%.0f", s.TotalPointsEarned-s.TotalPointsRedeemed),
		},
		Tables: []TableData{{
			Title: "Tier Upgrades", Headers: []string{"Transition", "Users"}, Rows: tierRows,
		}},
	}
}

func (rb *ReportBuilder) driverPerformanceCard(now time.Time) ReportCard {
	da := rb.engine.Driver
	top10 := da.TopDriversByTrips(10)

	rows := make([][]string, len(top10))
	for i, p := range top10 {
		rows[i] = []string{
			p.DriverID,
			p.VehicleType,
			fmt.Sprintf("%d", p.TotalTrips),
			fmt.Sprintf("%.2f", p.AvgRating),
			fmt.Sprintf("%.0f min", p.TotalOnlineMin),
			fmt.Sprintf("%d", p.InactivityFlags),
		}
	}

	// Zone distribution chart
	da.mu.RLock()
	zoneLabels := make([]string, 0, len(da.ZoneDistribution))
	zoneVals := make([]float64, 0, len(da.ZoneDistribution))
	for z, v := range da.ZoneDistribution {
		zoneLabels = append(zoneLabels, z)
		zoneVals = append(zoneVals, float64(v))
	}
	totalOnline := da.TotalOnlineDrivers
	fleetRating := da.AvgFleetRating
	da.mu.RUnlock()

	return ReportCard{
		ID: "driver-performance", Title: "Driver Performance", Category: "driver",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"currently_online": totalOnline,
			"avg_fleet_rating": fmt.Sprintf("%.2f", fleetRating),
			"total_drivers":    len(da.Profiles()),
		},
		Charts: []ChartData{{
			Type: "bar", Title: "Driver Online Count by Zone",
			Labels: zoneLabels,
			Series: []ChartSeries{{Name: "Online Drivers", Values: zoneVals}},
		}},
		Tables: []TableData{{
			Title:   "Top 10 Drivers by Trips",
			Headers: []string{"Driver ID", "Vehicle", "Trips", "Rating", "Online Time", "Inactivity Flags"},
			Rows:    rows,
		}},
	}
}

func (rb *ReportBuilder) routingEfficiencyCard(now time.Time) ReportCard {
	s := rb.engine.Routing.Stats()
	s.mu.RLock()
	defer s.mu.RUnlock()

	matchRate := 0.0
	if s.TotalRoutingRequests > 0 {
		matchRate = float64(s.SuccessfulMatches) / float64(s.TotalRoutingRequests) * 100
	}

	alerts := []Alert{}
	if matchRate < 80 {
		alerts = append(alerts, Alert{Level: "warning", Message: fmt.Sprintf("Driver match rate %.1f%% below 80%%", matchRate)})
	}

	// Zone efficiency table
	zoneRows := make([][]string, 0, len(s.ByZone))
	for _, z := range s.ByZone {
		zr := 0.0
		if z.TotalRequests > 0 {
			zr = float64(z.SuccessMatches) / float64(z.TotalRequests) * 100
		}
		zoneRows = append(zoneRows, []string{
			z.Zone,
			fmt.Sprintf("%d", z.TotalRequests),
			fmt.Sprintf("%.1f%%", zr),
			fmt.Sprintf("%.0f ms", z.AvgMatchTimeMs),
			fmt.Sprintf("%d", z.NoDriverCount),
		})
	}

	return ReportCard{
		ID: "routing-efficiency", Title: "Routing & Matching Efficiency", Category: "routing",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_requests":      s.TotalRoutingRequests,
			"match_rate":          fmt.Sprintf("%.1f%%", matchRate),
			"no_driver_found":     s.NoDriverFound,
			"avg_match_time_ms":   fmt.Sprintf("%.0f ms", s.AvgMatchTimeMs),
			"avg_distance_pickup": fmt.Sprintf("%.2f km", s.AvgDistanceToPickup),
			"avg_eta":             fmt.Sprintf("%.1f min", s.AvgETAMin),
		},
		Tables: []TableData{{
			Title:   "Zone Routing Performance",
			Headers: []string{"Zone", "Requests", "Match Rate", "Avg Match Time", "No Driver"},
			Rows:    zoneRows,
		}},
		Alerts: alerts,
	}
}

func (rb *ReportBuilder) userBehaviorCard(now time.Time) ReportCard {
	s := rb.engine.User.Stats()
	s.mu.RLock()
	defer s.mu.RUnlock()

	retentionRate := 0.0
	if s.TotalRegistered > 0 {
		retentionRate = float64(s.RepeatUsers) / float64(s.TotalRegistered) * 100
	}

	tierRows := make([][]string, 0, len(s.ByTier))
	for tier, count := range s.ByTier {
		tierRows = append(tierRows, []string{tier, fmt.Sprintf("%d", count)})
	}

	return ReportCard{
		ID: "user-behavior", Title: "User Behavior & Retention", Category: "user",
		GeneratedAt: now,
		Summary: map[string]interface{}{
			"total_registered": s.TotalRegistered,
			"total_banned":     s.TotalBanned,
			"total_deleted":    s.TotalDeleted,
			"repeat_users":     s.RepeatUsers,
			"retention_rate":   fmt.Sprintf("%.1f%%", retentionRate),
		},
		Tables: []TableData{{
			Title: "Users by Tier", Headers: []string{"Tier", "Count"}, Rows: tierRows,
		}},
	}
}

func (rb *ReportBuilder) serviceTypeCard(now time.Time) ReportCard {
	s := rb.engine.Trip.Overall()
	s.mu.RLock()
	defer s.mu.RUnlock()

	labels := make([]string, 0, len(s.ByServiceType))
	vals := make([]float64, 0, len(s.ByServiceType))
	for svc, count := range s.ByServiceType {
		labels = append(labels, svc)
		vals = append(vals, float64(count))
	}

	return ReportCard{
		ID: "service-type", Title: "Most Used Service Types", Category: "trip",
		GeneratedAt: now,
		Charts: []ChartData{{
			Type: "pie", Title: "Orders by Service Type",
			Labels: labels,
			Series: []ChartSeries{{Name: "Orders", Values: vals}},
		}},
	}
}
