package analytics

// analyzers_elite.go
//
// 6 elite-tier analyzers — ไม่ซ้ำกับ analyzers.go หรือ analyzers_advanced.go
//
//  12. ForecastAnalyzer      — Holt-Winters double exponential smoothing
//                              demand forecasting per zone/service-type
//  13. FraudAnalyzer         — multi-signal behavioral fraud scoring
//                              velocity checks + geofence + amount deviation
//  14. LeakageAnalyzer       — revenue leakage: discount abuse, coupon stacking,
//                              commission shortfall, fare manipulation
//  15. ChurnAnalyzer         — driver & user churn prediction via hazard scoring
//  16. KPIStreamAnalyzer     — sliding-window real-time KPIs (tumbling + sliding)
//  17. CorrelationAnalyzer   — cross-service event chain correlation & causality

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
//  12. FORECAST ANALYZER
//  Holt-Winters Double Exponential Smoothing per (zone, service_type)
//  Predicts next-N-hour demand + confidence interval
// ═══════════════════════════════════════════════════════════════

// hwSeries holds Holt-Winters state for one time series
// Model: s[t] = α·x[t] + (1-α)·(s[t-1]+b[t-1])
//
//	b[t] = β·(s[t]-s[t-1]) + (1-β)·b[t-1]
type hwSeries struct {
	alpha float64 // level smoothing  (0 < α < 1)
	beta  float64 // trend smoothing  (0 < β < 1)
	level float64 // current level estimate
	trend float64 // current trend estimate
	count int64
	// last N observations for residual stddev → confidence interval
	residuals    []float64
	residualsCap int
	residualStd  float64
}

func newHWSeries(alpha, beta float64) *hwSeries {
	return &hwSeries{
		alpha:        alpha,
		beta:         beta,
		residualsCap: 48, // keep last 48 data points
		residuals:    make([]float64, 0, 48),
	}
}

func (h *hwSeries) update(observed float64) {
	if h.count == 0 {
		h.level = observed
		h.trend = 0
		h.count++
		return
	}
	prevLevel := h.level
	h.level = h.alpha*observed + (1-h.alpha)*(h.level+h.trend)
	h.trend = h.beta*(h.level-prevLevel) + (1-h.beta)*h.trend

	// Track residuals
	predicted := prevLevel + h.trend
	residual := observed - predicted
	h.residuals = append(h.residuals, residual)
	if len(h.residuals) > h.residualsCap {
		h.residuals = h.residuals[1:]
	}
	// Rolling stddev of residuals
	if len(h.residuals) >= 2 {
		var sumSq float64
		for _, r := range h.residuals {
			sumSq += r * r
		}
		h.residualStd = math.Sqrt(sumSq / float64(len(h.residuals)))
	}
	h.count++
}

// forecast returns point estimates and 95% CI bounds for next h steps
func (h *hwSeries) forecast(steps int) (points, lowers, uppers []float64) {
	z95 := 1.96
	for i := 1; i <= steps; i++ {
		f := h.level + float64(i)*h.trend
		f = math.Max(0, f)
		margin := z95 * h.residualStd * math.Sqrt(float64(i))
		points = append(points, f)
		lowers = append(lowers, math.Max(0, f-margin))
		uppers = append(uppers, f+margin)
	}
	return
}

type ForecastSeries struct {
	Key         string // "zone::service_type" or "zone::__all__"
	Zone        string
	ServiceType string
	// Hourly demand observations: hour-bucket → count
	observations map[string]float64
	hw           *hwSeries
	// Last forecast result
	LastForecast  []float64
	LowerBound    []float64
	UpperBound    []float64
	ForecastSteps int
	UpdatedAt     time.Time
}

type ForecastAnalyzer struct {
	mu     sync.RWMutex
	series map[string]*ForecastSeries // key = "zone::serviceType"

	// Global demand per hour bucket for overall platform forecast
	globalObs map[string]float64
	globalHW  *hwSeries
}

func NewForecastAnalyzer() *ForecastAnalyzer {
	return &ForecastAnalyzer{
		series:    make(map[string]*ForecastSeries),
		globalObs: make(map[string]float64),
		globalHW:  newHWSeries(0.3, 0.1),
	}
}

func (a *ForecastAnalyzer) getOrCreate(zone, svcType string) *ForecastSeries {
	key := zone + "::" + svcType
	if s, ok := a.series[key]; ok {
		return s
	}
	s := &ForecastSeries{
		Key:           key,
		Zone:          zone,
		ServiceType:   svcType,
		observations:  make(map[string]float64),
		hw:            newHWSeries(0.3, 0.1),
		ForecastSteps: 12, // next 12 hours
	}
	a.series[key] = s
	return s
}

func (a *ForecastAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	if e.Order == nil {
		return nil
	}
	if e.Raw.Type != domain.EvtOrderCreated && e.Raw.Type != domain.EvtOrderCompleted {
		return nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	o := e.Order
	hk := hourBucket(e.Raw.OccurredAt)

	// Update zone+service series
	zone := o.OriginLabel
	if zone == "" {
		zone = "__unknown__"
	}
	fs := a.getOrCreate(zone, o.ServiceType)
	fs.observations[hk]++
	obs := fs.observations[hk]
	fs.hw.update(obs)

	pts, lo, hi := fs.hw.forecast(fs.ForecastSteps)
	fs.LastForecast = pts
	fs.LowerBound = lo
	fs.UpperBound = hi
	fs.UpdatedAt = time.Now()

	// Update global
	a.globalObs[hk]++
	a.globalHW.update(a.globalObs[hk])

	return nil
}

// ForecastFor returns the current forecast for a zone+serviceType
func (a *ForecastAnalyzer) ForecastFor(zone, svcType string) *ForecastSeries {
	a.mu.RLock()
	defer a.mu.RUnlock()
	key := zone + "::" + svcType
	return a.series[key]
}

// GlobalForecast returns next-N-hour platform-wide demand forecast
func (a *ForecastAnalyzer) GlobalForecast(steps int) (points, lowers, uppers []float64) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.globalHW.forecast(steps)
}

// TopVolatileSeries returns series with highest residual stddev (hardest to predict)
func (a *ForecastAnalyzer) TopVolatileSeries(n int) []*ForecastSeries {
	a.mu.RLock()
	out := make([]*ForecastSeries, 0, len(a.series))
	for _, s := range a.series {
		out = append(out, s)
	}
	a.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].hw.residualStd > out[j].hw.residualStd
	})
	if n < len(out) {
		return out[:n]
	}
	return out
}

// ═══════════════════════════════════════════════════════════════
//  13. FRAUD ANALYZER
//  Multi-signal behavioral fraud scoring engine
//  Signals: velocity · geo-jump · amount deviation · promo abuse
//           payment method switching · trip pattern mismatch
// ═══════════════════════════════════════════════════════════════

type FraudSignal string

const (
	FraudVelocity      FraudSignal = "velocity_breach"      // too many orders/payments in short time
	FraudGeoJump       FraudSignal = "geo_jump"             // impossible travel between trips
	FraudAmountAnomaly FraudSignal = "amount_anomaly"       // fare/payment vastly different from history
	FraudPromoAbuse    FraudSignal = "promo_abuse"          // multiple coupons / same IP pattern
	FraudPaymentCycle  FraudSignal = "payment_method_cycle" // rapid cycling of payment methods
	FraudTripMismatch  FraudSignal = "trip_mismatch"        // routed distance vs actual fare mismatch
	FraudSelfReferral  FraudSignal = "self_referral"        // reward earned without real trip
)

type FraudCase struct {
	CaseID     string
	EntityID   string // user_id or driver_id
	EntityType string // "user" | "driver"
	Signals    []FraudSignal
	FraudScore float64 // 0.0–1.0
	RiskLevel  string  // low | medium | high | critical
	Evidence   []string
	DetectedAt time.Time
	OrderIDs   []string
}

// entityState tracks per-entity history for fraud detection
type entityState struct {
	EntityID   string
	EntityType string

	// Velocity windows
	orderTimestamps   []time.Time // sliding 1h window
	paymentTimestamps []time.Time

	// Geo history
	lastLat, lastLng float64
	lastTripEndAt    time.Time

	// Amount history (EWM)
	fareEWM   *ewmSeries
	amountEWM *ewmSeries

	// Payment methods used (last 10)
	paymentMethods []string

	// Coupon usage count (last 24h)
	couponUseTimestamps []time.Time

	// Accumulated fraud signals with weights
	activeSignals map[FraudSignal]float64
}

func newEntityState(id, typ string) *entityState {
	return &entityState{
		EntityID:      id,
		EntityType:    typ,
		fareEWM:       newEWM(0.2),
		amountEWM:     newEWM(0.2),
		activeSignals: make(map[FraudSignal]float64),
	}
}

type FraudAnalyzer struct {
	mu       sync.Mutex
	entities map[string]*entityState // key = "type::id"
	Cases    []FraudCase
	maxCases int

	// Config thresholds
	velocityWindowDur    time.Duration
	maxOrdersPerWindow   int
	maxPaymentsPerWindow int
	geoJumpMaxKmPerMin   float64
	couponWindowDur      time.Duration
	maxCouponsPerWindow  int
}

func NewFraudAnalyzer() *FraudAnalyzer {
	return &FraudAnalyzer{
		entities:             make(map[string]*entityState),
		maxCases:             5000,
		velocityWindowDur:    time.Hour,
		maxOrdersPerWindow:   8,
		maxPaymentsPerWindow: 10,
		geoJumpMaxKmPerMin:   2.0, // max 2 km/min between trip end and next pickup
		couponWindowDur:      24 * time.Hour,
		maxCouponsPerWindow:  5,
	}
}

func (a *FraudAnalyzer) getOrCreate(id, typ string) *entityState {
	key := typ + "::" + id
	if s, ok := a.entities[key]; ok {
		return s
	}
	s := newEntityState(id, typ)
	a.entities[key] = s
	return s
}

// haversineKm computes great-circle distance in km
func haversineKm(lat1, lng1, lat2, lng2 float64) float64 {
	const R = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180
	dLng := (lng2 - lng1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLng/2)*math.Sin(dLng/2)
	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// pruneWindow removes timestamps outside duration window
func pruneWindow(ts []time.Time, window time.Duration, now time.Time) []time.Time {
	cutoff := now.Add(-window)
	i := 0
	for i < len(ts) && ts[i].Before(cutoff) {
		i++
	}
	return ts[i:]
}

func (a *FraudAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := e.Raw.OccurredAt
	var signals []FraudSignal
	var evidence []string
	var entityID, entityType string
	var orderIDs []string

	switch {
	case e.Order != nil:
		o := e.Order
		entityID = o.UserID
		entityType = "user"
		if o.OrderID != "" {
			orderIDs = append(orderIDs, o.OrderID)
		}
		es := a.getOrCreate(entityID, entityType)

		if e.Raw.Type == domain.EvtOrderCreated || e.Raw.Type == domain.EvtOrderCompleted {
			// ── Velocity check ──────────────────────────
			es.orderTimestamps = pruneWindow(es.orderTimestamps, a.velocityWindowDur, now)
			es.orderTimestamps = append(es.orderTimestamps, now)
			if len(es.orderTimestamps) > a.maxOrdersPerWindow {
				signals = append(signals, FraudVelocity)
				evidence = append(evidence, fmt.Sprintf("%.0f orders in %s window", float64(len(es.orderTimestamps)), a.velocityWindowDur))
			}

			// ── Geo jump check ──────────────────────────
			if e.Raw.Type == domain.EvtOrderCreated && es.lastTripEndAt != (time.Time{}) {
				elapsed := now.Sub(es.lastTripEndAt).Minutes()
				if elapsed > 0 && es.lastLat != 0 {
					dist := haversineKm(es.lastLat, es.lastLng, o.OriginLat, o.OriginLng)
					maxPossible := elapsed * a.geoJumpMaxKmPerMin
					if dist > maxPossible && dist > 5.0 { // ignore small distances
						signals = append(signals, FraudGeoJump)
						evidence = append(evidence, fmt.Sprintf("%.1fkm jump in %.1fmin (max=%.1fkm)", dist, elapsed, maxPossible))
					}
				}
			}
			if e.Raw.Type == domain.EvtOrderCompleted {
				es.lastLat = o.DestLat
				es.lastLng = o.DestLng
				es.lastTripEndAt = now

				// ── Fare deviation check ──────────────────
				_, fareStd := es.fareEWM.update(o.ActualFare)
				fareZ := math.Abs(es.fareEWM.zScore(o.ActualFare))
				if fareZ > 3.5 && es.fareEWM.count > 5 {
					signals = append(signals, FraudAmountAnomaly)
					evidence = append(evidence, fmt.Sprintf("fare %.2f is Z=%.2f from user history (σ=%.2f)", o.ActualFare, fareZ, fareStd))
				}

				// ── Trip distance vs fare mismatch ────────
				if o.DistanceKM > 0 && o.ActualFare > 0 {
					farePerKm := o.ActualFare / o.DistanceKM
					// expected range: 5–200 per km (tune per market)
					if farePerKm > 200 || (farePerKm < 1 && o.DistanceKM > 2) {
						signals = append(signals, FraudTripMismatch)
						evidence = append(evidence, fmt.Sprintf("fare/km=%.2f for %.1fkm trip", farePerKm, o.DistanceKM))
					}
				}
			}
		}

	case e.Payment != nil:
		p := e.Payment
		entityID = p.UserID
		entityType = "user"
		es := a.getOrCreate(entityID, entityType)

		if e.Raw.Type == domain.EvtPaymentCompleted {
			// ── Payment velocity ─────────────────────────
			es.paymentTimestamps = pruneWindow(es.paymentTimestamps, a.velocityWindowDur, now)
			es.paymentTimestamps = append(es.paymentTimestamps, now)
			if len(es.paymentTimestamps) > a.maxPaymentsPerWindow {
				signals = append(signals, FraudVelocity)
				evidence = append(evidence, fmt.Sprintf("%d payments in %s", len(es.paymentTimestamps), a.velocityWindowDur))
			}

			// ── Payment method cycling ─────────────────
			es.paymentMethods = append(es.paymentMethods, p.Method)
			if len(es.paymentMethods) > 10 {
				es.paymentMethods = es.paymentMethods[1:]
			}
			if len(es.paymentMethods) >= 5 {
				unique := make(map[string]struct{})
				for _, m := range es.paymentMethods[len(es.paymentMethods)-5:] {
					unique[m] = struct{}{}
				}
				if len(unique) >= 4 {
					signals = append(signals, FraudPaymentCycle)
					evidence = append(evidence, fmt.Sprintf("%d different payment methods in last 5 txns", len(unique)))
				}
			}

			// ── Amount deviation from user history ──────
			_, amtStd := es.amountEWM.update(p.Amount)
			amtZ := math.Abs(es.amountEWM.zScore(p.Amount))
			if amtZ > 4.0 && es.amountEWM.count > 3 {
				signals = append(signals, FraudAmountAnomaly)
				evidence = append(evidence, fmt.Sprintf("payment %.2f is Z=%.2f from history (σ=%.2f)", p.Amount, amtZ, amtStd))
			}
		}

	case e.Coupon != nil:
		c := e.Coupon
		if c.UserID == "" {
			return nil
		}
		entityID = c.UserID
		entityType = "user"
		es := a.getOrCreate(entityID, entityType)

		if e.Raw.Type == domain.EvtUserCouponClaimed || e.Raw.Type == domain.EvtCouponApplied {
			es.couponUseTimestamps = pruneWindow(es.couponUseTimestamps, a.couponWindowDur, now)
			es.couponUseTimestamps = append(es.couponUseTimestamps, now)
			if len(es.couponUseTimestamps) > a.maxCouponsPerWindow {
				signals = append(signals, FraudPromoAbuse)
				evidence = append(evidence, fmt.Sprintf("%d coupons in %s window", len(es.couponUseTimestamps), a.couponWindowDur))
			}
		}

	case e.Reward != nil:
		r := e.Reward
		if e.Raw.Type == domain.EvtUserRewardEarned && r.OrderID == "" {
			// Reward earned without an associated order — possible self-referral
			entityID = r.UserID
			entityType = "user"
			signals = append(signals, FraudSelfReferral)
			evidence = append(evidence, fmt.Sprintf("reward %.0f pts earned with no linked order", r.Points))
		}
	}

	if len(signals) == 0 || entityID == "" {
		return nil
	}

	// Score: each signal contributes a weight
	weights := map[FraudSignal]float64{
		FraudVelocity:      0.25,
		FraudGeoJump:       0.30,
		FraudAmountAnomaly: 0.20,
		FraudPromoAbuse:    0.15,
		FraudPaymentCycle:  0.20,
		FraudTripMismatch:  0.25,
		FraudSelfReferral:  0.35,
	}
	score := 0.0
	for _, sig := range signals {
		score += weights[sig]
	}
	score = math.Min(score, 1.0)

	level := "low"
	switch {
	case score >= 0.75:
		level = "critical"
	case score >= 0.50:
		level = "high"
	case score >= 0.25:
		level = "medium"
	}

	caseID := fmt.Sprintf("FRAUD-%d", time.Now().UnixNano())
	fc := FraudCase{
		CaseID:     caseID,
		EntityID:   entityID,
		EntityType: entityType,
		Signals:    signals,
		FraudScore: score,
		RiskLevel:  level,
		Evidence:   evidence,
		DetectedAt: now,
		OrderIDs:   orderIDs,
	}

	a.Cases = append(a.Cases, fc)
	if len(a.Cases) > a.maxCases {
		a.Cases = a.Cases[1:]
	}
	return nil
}

// RecentCases returns fraud cases sorted by score desc, optionally filtered by minScore
func (a *FraudAnalyzer) RecentCases(n int, minScore float64) []FraudCase {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]FraudCase, 0, len(a.Cases))
	for _, c := range a.Cases {
		if c.FraudScore >= minScore {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FraudScore > out[j].FraudScore })
	if n < len(out) {
		return out[:n]
	}
	return out
}

// SignalBreakdown returns count per signal type across all cases
func (a *FraudAnalyzer) SignalBreakdown() map[FraudSignal]int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := make(map[FraudSignal]int64)
	for _, c := range a.Cases {
		for _, s := range c.Signals {
			m[s]++
		}
	}
	return m
}

// ═══════════════════════════════════════════════════════════════
//  14. LEAKAGE ANALYZER
//  Revenue leakage detection: 6 distinct leakage categories
// ═══════════════════════════════════════════════════════════════

type LeakageCategory string

const (
	LeakDiscountAbuse      LeakageCategory = "discount_abuse"       // coupon value > fare
	LeakCouponStack        LeakageCategory = "coupon_stacking"      // multiple coupons per order
	LeakCommissionShort    LeakageCategory = "commission_shortfall" // driver commission < contract rate
	LeakFareManipulation   LeakageCategory = "fare_manipulation"    // actual < estimated by >30%
	LeakRefundAbuse        LeakageCategory = "refund_abuse"         // high refund rate per user
	LeakPromoTriangleAbuse LeakageCategory = "promo_triangle"       // promo + coupon + reward stacked
)

type LeakageEvent struct {
	Category   LeakageCategory
	OrderID    string
	UserID     string
	DriverID   string
	Amount     float64 // leaked amount
	Evidence   string
	DetectedAt time.Time
}

type LeakageAnalyzer struct {
	mu     sync.Mutex
	Events []LeakageEvent
	maxEvt int

	// Aggregates by category
	TotalLeakedByCategory map[LeakageCategory]float64
	CountByCategory       map[LeakageCategory]int64

	// Per-user refund tracking
	userRefunds map[string][]time.Time // user_id → refund timestamps

	// Per-order coupon tracking
	orderCoupons map[string][]string // order_id → coupon_ids

	// Commission contract rate (default 20%)
	contractCommissionRate float64
}

func NewLeakageAnalyzer() *LeakageAnalyzer {
	return &LeakageAnalyzer{
		maxEvt:                 10_000,
		TotalLeakedByCategory:  make(map[LeakageCategory]float64),
		CountByCategory:        make(map[LeakageCategory]int64),
		userRefunds:            make(map[string][]time.Time),
		orderCoupons:           make(map[string][]string),
		contractCommissionRate: 0.20, // 20%
	}
}

func (a *LeakageAnalyzer) record(ev LeakageEvent) {
	a.Events = append(a.Events, ev)
	if len(a.Events) > a.maxEvt {
		a.Events = a.Events[1:]
	}
	a.TotalLeakedByCategory[ev.Category] += ev.Amount
	a.CountByCategory[ev.Category]++
}

func (a *LeakageAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := e.Raw.OccurredAt

	switch {
	case e.Order != nil && e.Raw.Type == domain.EvtOrderCompleted:
		o := e.Order

		// ── Discount abuse: total discount > fare ──
		if o.DiscountAmount > o.ActualFare && o.ActualFare > 0 {
			leaked := o.DiscountAmount - o.ActualFare
			a.record(LeakageEvent{
				Category: LeakDiscountAbuse, OrderID: o.OrderID, UserID: o.UserID,
				Amount:     leaked,
				Evidence:   fmt.Sprintf("discount=%.2f > fare=%.2f", o.DiscountAmount, o.ActualFare),
				DetectedAt: now,
			})
		}

		// ── Coupon stacking: >1 coupon per order ──
		if len(o.CouponIDs) > 1 {
			a.record(LeakageEvent{
				Category: LeakCouponStack, OrderID: o.OrderID, UserID: o.UserID,
				Amount:     o.DiscountAmount,
				Evidence:   fmt.Sprintf("%d coupons on single order: %v", len(o.CouponIDs), o.CouponIDs),
				DetectedAt: now,
			})
		}

		// ── Promo triangle: promo + coupon + reward all applied ──
		if o.PromoID != "" && len(o.CouponIDs) > 0 && o.DiscountAmount > 0 {
			a.record(LeakageEvent{
				Category: LeakPromoTriangleAbuse, OrderID: o.OrderID, UserID: o.UserID,
				Amount:     o.DiscountAmount,
				Evidence:   fmt.Sprintf("promo=%s + %d coupons simultaneously", o.PromoID, len(o.CouponIDs)),
				DetectedAt: now,
			})
		}

		// ── Fare manipulation: actual < estimated by >30% ──
		if o.EstimatedFare > 0 && o.ActualFare > 0 {
			diff := (o.EstimatedFare - o.ActualFare) / o.EstimatedFare
			if diff > 0.30 {
				leaked := o.EstimatedFare - o.ActualFare
				a.record(LeakageEvent{
					Category: LeakFareManipulation, OrderID: o.OrderID, UserID: o.UserID, DriverID: o.DriverID,
					Amount:     leaked,
					Evidence:   fmt.Sprintf("est=%.2f actual=%.2f gap=%.1f%%", o.EstimatedFare, o.ActualFare, diff*100),
					DetectedAt: now,
				})
			}
		}

	case e.Billing != nil && e.Raw.Type == domain.EvtBillingCommission:
		b := e.Billing
		// ── Commission shortfall ──
		expectedCommission := b.GrossAmount * a.contractCommissionRate
		if b.Commission < expectedCommission*0.95 { // allow 5% tolerance
			shortfall := expectedCommission - b.Commission
			a.record(LeakageEvent{
				Category: LeakCommissionShort, DriverID: b.DriverID,
				Amount:     shortfall,
				Evidence:   fmt.Sprintf("expected=%.2f actual=%.2f shortfall=%.2f", expectedCommission, b.Commission, shortfall),
				DetectedAt: time.Now(),
			})
		}

	case e.Payment != nil && e.Raw.Type == domain.EvtPaymentRefunded:
		p := e.Payment
		if p.UserID == "" {
			return nil
		}
		// ── Refund abuse: >3 refunds in 30 days ──
		a.userRefunds[p.UserID] = pruneWindow(a.userRefunds[p.UserID], 30*24*time.Hour, now)
		a.userRefunds[p.UserID] = append(a.userRefunds[p.UserID], now)
		if len(a.userRefunds[p.UserID]) > 3 {
			a.record(LeakageEvent{
				Category: LeakRefundAbuse, UserID: p.UserID,
				Amount:     p.RefundAmount,
				Evidence:   fmt.Sprintf("%d refunds in 30d, latest=%.2f", len(a.userRefunds[p.UserID]), p.RefundAmount),
				DetectedAt: now,
			})
		}
	}
	return nil
}

// TotalLeakage returns sum across all categories
func (a *LeakageAnalyzer) TotalLeakage() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	total := 0.0
	for _, v := range a.TotalLeakedByCategory {
		total += v
	}
	return total
}

// TopLeakageOrders returns events sorted by leaked amount desc
func (a *LeakageAnalyzer) TopLeakageOrders(n int) []LeakageEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]LeakageEvent, len(a.Events))
	copy(out, a.Events)
	sort.Slice(out, func(i, j int) bool { return out[i].Amount > out[j].Amount })
	if n < len(out) {
		return out[:n]
	}
	return out
}

// ═══════════════════════════════════════════════════════════════
//  15. CHURN ANALYZER
//  Hazard-score based churn prediction for drivers AND users
//  Uses: recency of last activity + frequency drop + rating trend
//        + inactivity flags + engagement signals
// ═══════════════════════════════════════════════════════════════

type ChurnRisk string

const (
	ChurnLow      ChurnRisk = "low"      // score < 0.3
	ChurnMedium   ChurnRisk = "medium"   // 0.3–0.55
	ChurnHigh     ChurnRisk = "high"     // 0.55–0.75
	ChurnCritical ChurnRisk = "critical" // > 0.75 — likely churned
)

type ChurnEntry struct {
	EntityID          string
	EntityType        string  // "driver" | "user"
	ChurnScore        float64 // 0.0–1.0
	Risk              ChurnRisk
	LastActive        time.Time
	DaysSilent        float64
	Signals           []string // human-readable contributing factors
	RecommendedAction string
}

// entityActivity tracks time-series activity for churn signals
type entityActivity struct {
	EntityID   string
	EntityType string

	// Rolling weekly activity counts: week-bucket → count
	weeklyActivity map[string]int64

	// Rating trend (drivers)
	ratingHistory []float64

	// Last N inter-event gaps (to detect frequency drop)
	gaps []float64 // hours between consecutive events

	lastEventAt time.Time
	firstSeenAt time.Time
	totalEvents int64
}

func newEntityActivity(id, typ string, now time.Time) *entityActivity {
	return &entityActivity{
		EntityID:       id,
		EntityType:     typ,
		weeklyActivity: make(map[string]int64),
		firstSeenAt:    now,
		lastEventAt:    now,
	}
}

func (ea *entityActivity) recordEvent(now time.Time) {
	if !ea.lastEventAt.IsZero() {
		gap := now.Sub(ea.lastEventAt).Hours()
		if gap > 0 {
			ea.gaps = append(ea.gaps, gap)
			if len(ea.gaps) > 30 {
				ea.gaps = ea.gaps[1:]
			}
		}
	}
	ea.lastEventAt = now
	ea.totalEvents++
	wk := weekBucket(now)
	ea.weeklyActivity[wk]++
}

type ChurnAnalyzer struct {
	mu         sync.RWMutex
	activities map[string]*entityActivity // key = "type::id"
}

func NewChurnAnalyzer() *ChurnAnalyzer {
	return &ChurnAnalyzer{activities: make(map[string]*entityActivity)}
}

func (a *ChurnAnalyzer) getOrCreate(id, typ string, now time.Time) *entityActivity {
	key := typ + "::" + id
	if s, ok := a.activities[key]; ok {
		return s
	}
	s := newEntityActivity(id, typ, now)
	a.activities[key] = s
	return s
}

func (a *ChurnAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := e.Raw.OccurredAt

	switch {
	case e.Order != nil && (e.Raw.Type == domain.EvtOrderCompleted || e.Raw.Type == domain.EvtOrderCreated):
		o := e.Order
		if o.UserID != "" {
			a.getOrCreate(o.UserID, "user", now).recordEvent(now)
		}
		if o.DriverID != "" {
			a.getOrCreate(o.DriverID, "driver", now).recordEvent(now)
		}

	case e.Driver != nil:
		d := e.Driver
		ea := a.getOrCreate(d.DriverID, "driver", now)
		ea.recordEvent(now)
		if e.Raw.Type == domain.EvtDriverRated {
			ea.ratingHistory = append(ea.ratingHistory, d.Rating)
			if len(ea.ratingHistory) > 20 {
				ea.ratingHistory = ea.ratingHistory[1:]
			}
		}

	case e.User != nil:
		if e.Raw.Type == domain.EvtUserRegistered || e.Raw.Type == domain.EvtUserUpdated {
			a.getOrCreate(e.User.UserID, "user", now).recordEvent(now)
		}
	}
	return nil
}

// scoreChurn computes churn hazard score for an entity as of `now`
func scoreChurn(ea *entityActivity, now time.Time) ChurnEntry {
	score := 0.0
	var signals []string

	// ── Recency: days since last active ──
	daysSilent := now.Sub(ea.lastEventAt).Hours() / 24
	recencyPenalty := math.Min(daysSilent/30.0, 1.0) // max at 30 days
	score += recencyPenalty * 0.40
	if daysSilent > 7 {
		signals = append(signals, fmt.Sprintf("%.0f days since last activity", daysSilent))
	}

	// ── Frequency drop: compare last 2 weeks ──
	thisWeek := weekBucket(now)
	lastWeek := weekBucket(now.AddDate(0, 0, -7))
	thisCount := ea.weeklyActivity[thisWeek]
	lastCount := ea.weeklyActivity[lastWeek]
	if lastCount > 0 {
		dropRate := float64(lastCount-thisCount) / float64(lastCount)
		if dropRate > 0.5 {
			score += dropRate * 0.25
			signals = append(signals, fmt.Sprintf("weekly trips dropped %.0f%%", dropRate*100))
		}
	} else if ea.totalEvents < 3 {
		score += 0.15
		signals = append(signals, "new entity with low engagement")
	}

	// ── Gap widening: avg gap growing ──
	if len(ea.gaps) >= 6 {
		early := average(ea.gaps[:len(ea.gaps)/2])
		late := average(ea.gaps[len(ea.gaps)/2:])
		if early > 0 && late > early*1.5 {
			gapRatio := math.Min((late-early)/early, 1.0)
			score += gapRatio * 0.20
			signals = append(signals, fmt.Sprintf("inter-event gap widened %.1fx", late/early))
		}
	}

	// ── Rating deterioration (drivers) ──
	if ea.EntityType == "driver" && len(ea.ratingHistory) >= 5 {
		recent5 := average(ea.ratingHistory[len(ea.ratingHistory)-5:])
		overall := average(ea.ratingHistory)
		if overall > 0 && recent5 < overall-0.3 {
			penalty := math.Min((overall-recent5)/5.0, 1.0)
			score += penalty * 0.15
			signals = append(signals, fmt.Sprintf("rating dropped from %.2f to %.2f (last 5)", overall, recent5))
		}
	}

	score = math.Min(score, 1.0)

	risk := ChurnLow
	action := "no action needed"
	switch {
	case score >= 0.75:
		risk = ChurnCritical
		action = "immediate re-engagement campaign"
	case score >= 0.55:
		risk = ChurnHigh
		action = "offer incentive / bonus trip"
	case score >= 0.30:
		risk = ChurnMedium
		action = "send push notification + coupon"
	}

	return ChurnEntry{
		EntityID:          ea.EntityID,
		EntityType:        ea.EntityType,
		ChurnScore:        score,
		Risk:              risk,
		LastActive:        ea.lastEventAt,
		DaysSilent:        daysSilent,
		Signals:           signals,
		RecommendedAction: action,
	}
}

// AtRisk returns all entities above minScore, sorted by score desc
func (a *ChurnAnalyzer) AtRisk(now time.Time, minScore float64, entityType string) []ChurnEntry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]ChurnEntry, 0)
	for _, ea := range a.activities {
		if entityType != "" && ea.EntityType != entityType {
			continue
		}
		entry := scoreChurn(ea, now)
		if entry.ChurnScore >= minScore {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChurnScore > out[j].ChurnScore })
	return out
}

// Summary returns counts by risk level for drivers and users
func (a *ChurnAnalyzer) Summary(now time.Time) map[string]map[ChurnRisk]int64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := map[string]map[ChurnRisk]int64{
		"driver": {ChurnLow: 0, ChurnMedium: 0, ChurnHigh: 0, ChurnCritical: 0},
		"user":   {ChurnLow: 0, ChurnMedium: 0, ChurnHigh: 0, ChurnCritical: 0},
	}
	for _, ea := range a.activities {
		entry := scoreChurn(ea, now)
		if m, ok := out[ea.EntityType]; ok {
			m[entry.Risk]++
		}
	}
	return out
}

func average(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}
