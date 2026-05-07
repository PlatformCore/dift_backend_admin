package analytics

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

// ─────────────────────────────────────────────
//  Shared time-bucket helpers
// ─────────────────────────────────────────────

func hourBucket(t time.Time) string  { return t.Format("2006-01-02T15") }
func dayBucket(t time.Time) string   { return t.Format("2006-01-02") }
func weekBucket(t time.Time) string  { y, w := t.ISOWeek(); return fmt.Sprintf("%d-W%02d", y, w) }
func monthBucket(t time.Time) string { return t.Format("2006-01") }

// ─────────────────────────────────────────────
//  1. TRIP / ORDER ANALYZER
// ─────────────────────────────────────────────

type TripStats struct {
	TotalOrders      int64
	CompletedOrders  int64
	CancelledOrders  int64
	TotalDistanceKM  float64
	TotalDurationMin float64
	TotalFare        float64
	AvgFare          float64
	AvgDistanceKM    float64
	AvgDurationMin   float64

	// Heatmaps
	ByHour        [24]int64        // index = hour 0-23
	ByDayOfWeek   map[string]int64 // Mon..Sun
	ByServiceType map[string]int64

	// Top destinations (label → count)
	TopDestinations map[string]int64
	TopOrigins      map[string]int64

	// Route pairs (origin::dest → count)
	TopRoutePairs map[string]int64

	// Cancellation reasons
	CancelReasons map[string]int64

	mu sync.RWMutex
}

func NewTripStats() *TripStats {
	return &TripStats{
		ByDayOfWeek:     make(map[string]int64),
		ByServiceType:   make(map[string]int64),
		TopDestinations: make(map[string]int64),
		TopOrigins:      make(map[string]int64),
		TopRoutePairs:   make(map[string]int64),
		CancelReasons:   make(map[string]int64),
	}
}

type TripAnalyzer struct {
	mu      sync.RWMutex
	overall *TripStats
	daily   map[string]*TripStats // key = dayBucket
}

func NewTripAnalyzer() *TripAnalyzer {
	return &TripAnalyzer{
		overall: NewTripStats(),
		daily:   make(map[string]*TripStats),
	}
}

func (a *TripAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	if e.Order == nil {
		return nil
	}
	o := e.Order
	day := dayBucket(e.Raw.OccurredAt)

	a.mu.Lock()
	if _, ok := a.daily[day]; !ok {
		a.daily[day] = NewTripStats()
	}
	daily := a.daily[day]
	a.mu.Unlock()

	update := func(s *TripStats) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.TotalOrders++
		switch e.Raw.Type {
		case domain.EvtOrderCompleted:
			s.CompletedOrders++
			s.TotalFare += o.ActualFare
			s.TotalDistanceKM += o.DistanceKM
			s.TotalDurationMin += o.DurationMin
			if s.CompletedOrders > 0 {
				s.AvgFare = s.TotalFare / float64(s.CompletedOrders)
				s.AvgDistanceKM = s.TotalDistanceKM / float64(s.CompletedOrders)
				s.AvgDurationMin = s.TotalDurationMin / float64(s.CompletedOrders)
			}
		case domain.EvtOrderCancelled:
			s.CancelledOrders++
			if o.CancelReason != "" {
				s.CancelReasons[o.CancelReason]++
			}
		}
		if o.HourOfDay >= 0 && o.HourOfDay < 24 {
			s.ByHour[o.HourOfDay]++
		}
		s.ByDayOfWeek[o.DayOfWeek]++
		s.ByServiceType[o.ServiceType]++
		if o.DestLabel != "" {
			s.TopDestinations[o.DestLabel]++
		}
		if o.OriginLabel != "" {
			s.TopOrigins[o.OriginLabel]++
		}
		if o.OriginLabel != "" && o.DestLabel != "" {
			pair := o.OriginLabel + " → " + o.DestLabel
			s.TopRoutePairs[pair]++
		}
	}

	update(a.overall)
	update(daily)
	return nil
}

// TopN returns top-n entries from a string→count map
func TopN(m map[string]int64, n int) []KV {
	kvs := make([]KV, 0, len(m))
	for k, v := range m {
		kvs = append(kvs, KV{Key: k, Val: v})
	}
	sort.Slice(kvs, func(i, j int) bool { return kvs[i].Val > kvs[j].Val })
	if n < len(kvs) {
		kvs = kvs[:n]
	}
	return kvs
}

type KV struct {
	Key string
	Val int64
}

func (a *TripAnalyzer) Overall() *TripStats { return a.overall }
func (a *TripAnalyzer) Daily(day string) *TripStats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.daily[day]
}

// ─────────────────────────────────────────────
//  2. FINANCIAL ANALYZER
// ─────────────────────────────────────────────

type FinancialSnapshot struct {
	// Revenue
	GrossRevenue    float64
	NetRevenue      float64
	TotalCommission float64
	CommissionRate  float64 // avg %

	// Payment methods
	ByMethod map[string]float64 // method → total amount

	// Refunds & failures
	TotalRefunds   float64
	RefundCount    int64
	FailedPayments int64
	FailureReasons map[string]int64

	// Driver financials
	TotalDriverDebt   float64
	ActiveDebtDrivers int64
	TotalSettled      float64

	// Discounts applied via coupons/promos
	TotalDiscount float64

	// Trend: bucket → revenue
	RevenueTrend map[string]float64 // day bucket → amount

	mu sync.RWMutex
}

func NewFinancialSnapshot() *FinancialSnapshot {
	return &FinancialSnapshot{
		ByMethod:       make(map[string]float64),
		FailureReasons: make(map[string]int64),
		RevenueTrend:   make(map[string]float64),
	}
}

type FinancialAnalyzer struct {
	snap *FinancialSnapshot
}

func NewFinancialAnalyzer() *FinancialAnalyzer {
	return &FinancialAnalyzer{snap: NewFinancialSnapshot()}
}

func (a *FinancialAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	s := a.snap
	s.mu.Lock()
	defer s.mu.Unlock()

	day := dayBucket(e.Raw.OccurredAt)

	switch {
	case e.Payment != nil:
		p := e.Payment
		switch e.Raw.Type {
		case domain.EvtPaymentCompleted:
			s.GrossRevenue += p.Amount
			s.RevenueTrend[day] += p.Amount
			s.ByMethod[p.Method] += p.Amount
		case domain.EvtPaymentRefunded:
			s.TotalRefunds += p.RefundAmount
			s.RefundCount++
			s.GrossRevenue -= p.RefundAmount
		case domain.EvtPaymentFailed:
			s.FailedPayments++
			if p.FailureReason != "" {
				s.FailureReasons[p.FailureReason]++
			}
		}

	case e.Billing != nil:
		b := e.Billing
		switch e.Raw.Type {
		case domain.EvtBillingCommission:
			s.TotalCommission += b.Commission
			s.NetRevenue = s.GrossRevenue - s.TotalCommission
			if b.GrossAmount > 0 {
				// rolling avg commission rate
				s.CommissionRate = s.TotalCommission / s.GrossRevenue * 100
			}
		case domain.EvtBillingDebtUpdated:
			s.TotalDriverDebt += b.DebtAmount
			if b.DebtAmount > 0 {
				s.ActiveDebtDrivers++
			}
		case domain.EvtBillingSettlement:
			s.TotalSettled += b.NetPayable
			s.TotalDriverDebt = math.Max(0, s.TotalDriverDebt-b.DebtAmount)
		}

	case e.Order != nil && e.Raw.Type == domain.EvtOrderCompleted:
		s.TotalDiscount += e.Order.DiscountAmount
	}

	return nil
}

func (a *FinancialAnalyzer) Snapshot() *FinancialSnapshot { return a.snap }

// ─────────────────────────────────────────────
//  3. COUPON & PROMOTION ANALYZER
// ─────────────────────────────────────────────

type CouponStats struct {
	TotalCouponsCreated int64
	TotalClaimed        int64
	TotalUsed           int64
	TotalExpired        int64
	TotalDiscountGiven  float64
	AvgDiscountPerUse   float64

	// By type
	ByDiscountType map[string]int64 // fixed | percent

	// Top coupons used
	TopCoupons map[string]int64 // code → use count

	// Promotion stats
	ActivePromos int64
	PromoOrders  map[string]int64 // promo_id → order count

	// User reward stats
	TotalPointsEarned   float64
	TotalPointsRedeemed float64
	TierUpgrades        map[string]int64 // "bronze→silver" → count

	mu sync.RWMutex
}

func NewCouponStats() *CouponStats {
	return &CouponStats{
		ByDiscountType: make(map[string]int64),
		TopCoupons:     make(map[string]int64),
		PromoOrders:    make(map[string]int64),
		TierUpgrades:   make(map[string]int64),
	}
}

type CouponAnalyzer struct {
	stats *CouponStats
}

func NewCouponAnalyzer() *CouponAnalyzer {
	return &CouponAnalyzer{stats: NewCouponStats()}
}

func (a *CouponAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	s := a.stats
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case e.Coupon != nil:
		c := e.Coupon
		switch e.Raw.Type {
		case domain.EvtCouponCreated:
			s.TotalCouponsCreated++
		case domain.EvtUserCouponClaimed:
			s.TotalClaimed++
		case domain.EvtCouponApplied, domain.EvtUserCouponUsed:
			s.TotalUsed++
			s.TotalDiscountGiven += c.DiscountValue
			if s.TotalUsed > 0 {
				s.AvgDiscountPerUse = s.TotalDiscountGiven / float64(s.TotalUsed)
			}
			s.ByDiscountType[c.DiscountType]++
			if c.Code != "" {
				s.TopCoupons[c.Code]++
			}
		case domain.EvtCouponExpired:
			s.TotalExpired++
		case domain.EvtPromoActivated:
			s.ActivePromos++
		case domain.EvtPromoDeactivated:
			s.ActivePromos = max64(0, s.ActivePromos-1)
		}

	case e.Order != nil && e.Order.PromoID != "" && e.Raw.Type == domain.EvtOrderCompleted:
		s.PromoOrders[e.Order.PromoID]++

	case e.Reward != nil:
		r := e.Reward
		switch e.Raw.Type {
		case domain.EvtUserRewardEarned:
			s.TotalPointsEarned += r.Points
		case domain.EvtUserRewardRedeemed:
			s.TotalPointsRedeemed += r.Points
		}
		if r.TierBefore != "" && r.TierAfter != "" && r.TierBefore != r.TierAfter {
			key := r.TierBefore + "→" + r.TierAfter
			s.TierUpgrades[key]++
		}
	}

	return nil
}

func (a *CouponAnalyzer) Stats() *CouponStats { return a.stats }

// ─────────────────────────────────────────────
//  4. DRIVER BEHAVIOR ANALYZER
// ─────────────────────────────────────────────

type DriverProfile struct {
	DriverID        string
	TotalTrips      int64
	TotalOnlineMin  float64
	TotalOfflineMin float64
	AvgRating       float64
	RatingCount     int64
	TotalRatings    float64
	InactivityFlags int64
	ZoneActivity    map[string]int64 // zone → trips
	VehicleType     string
	LastSeen        time.Time
}

type DriverAnalyzer struct {
	mu      sync.RWMutex
	drivers map[string]*DriverProfile

	// Aggregate stats
	TotalOnlineDrivers int64
	AvgFleetRating     float64
	ZoneDistribution   map[string]int64
}

func NewDriverAnalyzer() *DriverAnalyzer {
	return &DriverAnalyzer{
		drivers:          make(map[string]*DriverProfile),
		ZoneDistribution: make(map[string]int64),
	}
}

func (a *DriverAnalyzer) getOrCreate(driverID string) *DriverProfile {
	if p, ok := a.drivers[driverID]; ok {
		return p
	}
	p := &DriverProfile{
		DriverID:     driverID,
		ZoneActivity: make(map[string]int64),
	}
	a.drivers[driverID] = p
	return p
}

func (a *DriverAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	if e.Driver == nil && e.Order == nil {
		return nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if e.Driver != nil {
		d := e.Driver
		p := a.getOrCreate(d.DriverID)
		p.VehicleType = d.VehicleType
		p.LastSeen = e.Raw.OccurredAt

		switch e.Raw.Type {
		case domain.EvtDriverOnline:
			a.TotalOnlineDrivers++
			a.ZoneDistribution[d.ZoneName]++
		case domain.EvtDriverOffline:
			a.TotalOnlineDrivers = max64(0, a.TotalOnlineDrivers-1)
			p.TotalOnlineMin += d.OnlineDurMin
		case domain.EvtDriverRated:
			p.RatingCount++
			p.TotalRatings += d.Rating
			p.AvgRating = p.TotalRatings / float64(p.RatingCount)
		case domain.EvtDriverInactive:
			p.InactivityFlags++
		}
	}

	if e.Order != nil && e.Order.DriverID != "" {
		if e.Raw.Type == domain.EvtOrderCompleted {
			p := a.getOrCreate(e.Order.DriverID)
			p.TotalTrips++
		}
	}

	// Recompute fleet avg rating
	var totalRating float64
	var ratedCount int64
	for _, p := range a.drivers {
		if p.RatingCount > 0 {
			totalRating += p.AvgRating
			ratedCount++
		}
	}
	if ratedCount > 0 {
		a.AvgFleetRating = totalRating / float64(ratedCount)
	}

	return nil
}

func (a *DriverAnalyzer) Profiles() map[string]*DriverProfile {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cp := make(map[string]*DriverProfile, len(a.drivers))
	for k, v := range a.drivers {
		cp[k] = v
	}
	return cp
}

func (a *DriverAnalyzer) TopDriversByTrips(n int) []*DriverProfile {
	profiles := make([]*DriverProfile, 0)
	a.mu.RLock()
	for _, p := range a.drivers {
		profiles = append(profiles, p)
	}
	a.mu.RUnlock()
	sort.Slice(profiles, func(i, j int) bool {
		return profiles[i].TotalTrips > profiles[j].TotalTrips
	})
	if n < len(profiles) {
		return profiles[:n]
	}
	return profiles
}

// ─────────────────────────────────────────────
//  5. ROUTING & ZONE ANALYZER
// ─────────────────────────────────────────────

type RouteStats struct {
	TotalRoutingRequests int64
	SuccessfulMatches    int64
	NoDriverFound        int64
	AvgMatchTimeMs       float64
	AvgDistanceToPickup  float64
	AvgETAMin            float64

	ByZone map[string]*ZoneStats
	mu     sync.RWMutex
}

type ZoneStats struct {
	Zone           string
	TotalRequests  int64
	SuccessMatches int64
	AvgMatchTimeMs float64
	totalMatchTime float64
	NoDriverCount  int64
}

func NewRouteStats() *RouteStats {
	return &RouteStats{ByZone: make(map[string]*ZoneStats)}
}

type RoutingAnalyzer struct {
	stats *RouteStats
	// Cumulative for avg
	totalMatchTime    float64
	totalDistToPickup float64
	totalETA          float64
}

func NewRoutingAnalyzer() *RoutingAnalyzer {
	return &RoutingAnalyzer{stats: NewRouteStats()}
}

func (a *RoutingAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	if e.Routing == nil {
		return nil
	}
	r := e.Routing
	s := a.stats
	s.mu.Lock()
	defer s.mu.Unlock()

	s.TotalRoutingRequests++

	if _, ok := s.ByZone[r.ZoneName]; !ok {
		s.ByZone[r.ZoneName] = &ZoneStats{Zone: r.ZoneName}
	}
	z := s.ByZone[r.ZoneName]
	z.TotalRequests++

	switch e.Raw.Type {
	case domain.EvtRoutingMatched:
		s.SuccessfulMatches++
		z.SuccessMatches++
		a.totalMatchTime += float64(r.MatchTimeMs)
		a.totalDistToPickup += r.DistanceToPickup
		a.totalETA += r.ETAMin
		z.totalMatchTime += float64(r.MatchTimeMs)
		if z.SuccessMatches > 0 {
			z.AvgMatchTimeMs = z.totalMatchTime / float64(z.SuccessMatches)
		}
		if s.SuccessfulMatches > 0 {
			s.AvgMatchTimeMs = a.totalMatchTime / float64(s.SuccessfulMatches)
			s.AvgDistanceToPickup = a.totalDistToPickup / float64(s.SuccessfulMatches)
			s.AvgETAMin = a.totalETA / float64(s.SuccessfulMatches)
		}

	case domain.EvtRoutingNoDriver:
		s.NoDriverFound++
		z.NoDriverCount++
	}

	return nil
}

func (a *RoutingAnalyzer) Stats() *RouteStats { return a.stats }

// ─────────────────────────────────────────────
//  6. USER BEHAVIOR ANALYZER
// ─────────────────────────────────────────────

type UserBehaviorStats struct {
	TotalRegistered int64
	TotalBanned     int64
	TotalDeleted    int64
	ByTier          map[string]int64 // tier → count of active users

	// Retention proxy: users with >1 order
	RepeatUsers int64
	userOrders  map[string]int64

	mu sync.RWMutex
}

func NewUserBehaviorStats() *UserBehaviorStats {
	return &UserBehaviorStats{
		ByTier:     make(map[string]int64),
		userOrders: make(map[string]int64),
	}
}

type UserAnalyzer struct {
	stats *UserBehaviorStats
}

func NewUserAnalyzer() *UserAnalyzer {
	return &UserAnalyzer{stats: NewUserBehaviorStats()}
}

func (a *UserAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	s := a.stats
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case e.User != nil:
		u := e.User
		switch e.Raw.Type {
		case domain.EvtUserRegistered:
			s.TotalRegistered++
			s.ByTier[u.Tier]++
		case domain.EvtUserBanned:
			s.TotalBanned++
		case domain.EvtUserDeleted:
			s.TotalDeleted++
		case domain.EvtUserUpdated:
			// tier change tracked via tier field comparison would need prev state
			s.ByTier[u.Tier]++
		}

	case e.Order != nil && e.Raw.Type == domain.EvtOrderCompleted:
		uid := e.Order.UserID
		s.userOrders[uid]++
		if s.userOrders[uid] == 2 {
			s.RepeatUsers++ // first time hitting 2 orders = repeat user
		}
	}

	return nil
}

func (a *UserAnalyzer) Stats() *UserBehaviorStats { return a.stats }

// ─────────────────────────────────────────────
//  Helpers
// ─────────────────────────────────────────────

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
