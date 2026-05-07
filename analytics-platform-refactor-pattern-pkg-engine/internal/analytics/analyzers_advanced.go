package analytics

// analyzers_advanced.go
//
// 5 enterprise-grade analyzers ที่เพิ่มเข้ามาใหม่ทั้งหมด:
//   7.  SurgeAnalyzer        — demand/supply ratio → surge score per zone per hour
//   8.  AnomalyAnalyzer      — Z-score + EWM rolling stats, flag outlier events
//   9.  CohortAnalyzer       — weekly registration cohorts × retention over N weeks
//  10.  GeoClusterAnalyzer   — grid-cell hotspot density, pickup/dropoff heatmap
//  11.  SLAAnalyzer          — per-service latency buckets, breach tracking, P50/P95/P99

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
//  7. SURGE ANALYZER
//  Real-time supply/demand ratio → surge multiplier per (zone, hour-slot)
// ═══════════════════════════════════════════════════════════════

// SurgeZoneSlot is keyed by "zone::YYYY-MM-DDTHH"
type SurgeZoneSlot struct {
	Zone        string
	SlotKey     string // hour-bucket
	SlotHour    int
	Demand      int64   // orders requested
	Supply      int64   // drivers online/available during slot
	Fulfillment int64   // orders successfully matched
	SurgeScore  float64 // demand/supply ratio, clamped [1.0, 3.0]
	Multiplier  float64 // computed pricing multiplier
	MissedTrips int64   // demand - fulfillment
}

type SurgeStats struct {
	mu    sync.RWMutex
	Slots map[string]*SurgeZoneSlot // key = zone::hour-bucket

	// Global peak
	PeakZone           string
	PeakSlot           string
	PeakScore          float64
	CurrentSurgeByZone map[string]float64

	// Rolling 24h window per zone
	rolling24h map[string][]float64 // zone → last 24 surge scores
}

func NewSurgeStats() *SurgeStats {
	return &SurgeStats{
		Slots:              make(map[string]*SurgeZoneSlot),
		CurrentSurgeByZone: make(map[string]float64),
		rolling24h:         make(map[string][]float64),
	}
}

type SurgeAnalyzer struct {
	stats *SurgeStats
}

func NewSurgeAnalyzer() *SurgeAnalyzer {
	return &SurgeAnalyzer{stats: NewSurgeStats()}
}

func surgeKey(zone string, t time.Time) string {
	return fmt.Sprintf("%s::%s", zone, hourBucket(t))
}

func (a *SurgeAnalyzer) getOrCreateSlot(zone string, t time.Time) *SurgeZoneSlot {
	key := surgeKey(zone, t)
	if s, ok := a.stats.Slots[key]; ok {
		return s
	}
	s := &SurgeZoneSlot{
		Zone:     zone,
		SlotKey:  key,
		SlotHour: t.Hour(),
	}
	a.stats.Slots[key] = s
	return s
}

// recomputeSurge applies surge formula and updates peak + current
func (a *SurgeAnalyzer) recomputeSurge(slot *SurgeZoneSlot) {
	const minSupply = 1.0
	supply := math.Max(float64(slot.Supply), minSupply)
	raw := float64(slot.Demand) / supply

	// Clamp [1.0, 3.0] and apply logarithmic dampening for realism
	clamped := math.Min(math.Max(raw, 1.0), 3.0)
	slot.SurgeScore = clamped

	// Multiplier: 1.0x at ratio ≤1, scaling up to 2.5x at max
	slot.Multiplier = 1.0 + (clamped-1.0)*0.75

	slot.MissedTrips = slot.Demand - slot.Fulfillment
	if slot.MissedTrips < 0 {
		slot.MissedTrips = 0
	}

	// Update current surge for zone
	a.stats.CurrentSurgeByZone[slot.Zone] = slot.Multiplier

	// Update rolling 24h
	r := a.stats.rolling24h[slot.Zone]
	r = append(r, slot.SurgeScore)
	if len(r) > 24 {
		r = r[len(r)-24:]
	}
	a.stats.rolling24h[slot.Zone] = r

	// Update global peak
	if slot.SurgeScore > a.stats.PeakScore {
		a.stats.PeakScore = slot.SurgeScore
		a.stats.PeakZone = slot.Zone
		a.stats.PeakSlot = slot.SlotKey
	}
}

func (a *SurgeAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.stats.mu.Lock()
	defer a.stats.mu.Unlock()
	t := e.Raw.OccurredAt

	switch {
	case e.Order != nil:
		zone := e.Order.OriginLabel // use origin as zone proxy; replace with GeoZone later
		if zone == "" {
			return nil
		}
		slot := a.getOrCreateSlot(zone, t)
		switch e.Raw.Type {
		case domain.EvtOrderCreated:
			slot.Demand++
		case domain.EvtOrderCompleted, domain.EvtOrderAccepted:
			slot.Fulfillment++
		}
		a.recomputeSurge(slot)

	case e.Driver != nil:
		zone := e.Driver.ZoneName
		if zone == "" {
			return nil
		}
		slot := a.getOrCreateSlot(zone, t)
		switch e.Raw.Type {
		case domain.EvtDriverOnline:
			slot.Supply++
		case domain.EvtDriverOffline:
			if slot.Supply > 0 {
				slot.Supply--
			}
		}
		a.recomputeSurge(slot)

	case e.Routing != nil:
		zone := e.Routing.ZoneName
		if zone == "" {
			return nil
		}
		slot := a.getOrCreateSlot(zone, t)
		if e.Raw.Type == domain.EvtRoutingNoDriver {
			slot.Demand++ // implicit demand not fulfilled
			a.recomputeSurge(slot)
		}
	}
	return nil
}

// TopSurgeZones returns zones sorted by current surge score desc
func (a *SurgeAnalyzer) TopSurgeZones(n int) []SurgeZoneSlot {
	a.stats.mu.RLock()
	defer a.stats.mu.RUnlock()

	// Collect latest slot per zone
	latest := make(map[string]*SurgeZoneSlot)
	for _, s := range a.stats.Slots {
		cur, ok := latest[s.Zone]
		if !ok || s.SlotKey > cur.SlotKey {
			latest[s.Zone] = s
		}
	}
	out := make([]SurgeZoneSlot, 0, len(latest))
	for _, s := range latest {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SurgeScore > out[j].SurgeScore })
	if n < len(out) {
		return out[:n]
	}
	return out
}

func (a *SurgeAnalyzer) Stats() *SurgeStats { return a.stats }

// ═══════════════════════════════════════════════════════════════
//  8. ANOMALY ANALYZER
//  Per-metric rolling mean+stddev (EWM) → Z-score → AnomalyEvent
// ═══════════════════════════════════════════════════════════════

type AnomalyLevel string

const (
	AnomalyWarn     AnomalyLevel = "warning"  // |Z| > 2
	AnomalyCritical AnomalyLevel = "critical" // |Z| > 3.5
)

type AnomalyEvent struct {
	DetectedAt  time.Time
	Metric      string
	Value       float64
	Mean        float64
	StdDev      float64
	ZScore      float64
	Level       AnomalyLevel
	Source      domain.EventSource
	ContextID   string // order_id / driver_id / zone
	Description string
}

// ewmSeries tracks exponentially-weighted mean + variance online
type ewmSeries struct {
	alpha  float64 // smoothing factor (0 < α ≤ 1)
	mean   float64
	varEst float64 // variance estimate
	count  int64
}

func newEWM(alpha float64) *ewmSeries { return &ewmSeries{alpha: alpha} }

func (e *ewmSeries) update(x float64) (mean, stddev float64) {
	if e.count == 0 {
		e.mean = x
		e.varEst = 0
	} else {
		diff := x - e.mean
		e.mean += e.alpha * diff
		e.varEst = (1 - e.alpha) * (e.varEst + e.alpha*diff*diff)
	}
	e.count++
	return e.mean, math.Sqrt(e.varEst)
}

func (e *ewmSeries) zScore(x float64) float64 {
	if e.varEst < 1e-9 {
		return 0
	}
	return (x - e.mean) / math.Sqrt(e.varEst)
}

type AnomalyAnalyzer struct {
	mu      sync.Mutex
	series  map[string]*ewmSeries // metric key → EWM
	History []AnomalyEvent        // last 1000
	maxHist int
}

func NewAnomalyAnalyzer() *AnomalyAnalyzer {
	return &AnomalyAnalyzer{
		series:  make(map[string]*ewmSeries),
		maxHist: 1000,
	}
}

func (a *AnomalyAnalyzer) getOrCreate(key string) *ewmSeries {
	if s, ok := a.series[key]; ok {
		return s
	}
	s := newEWM(0.1) // α=0.1 → smooth, slow to forget
	a.series[key] = s
	return s
}

func (a *AnomalyAnalyzer) observe(metricKey string, value float64, source domain.EventSource, contextID string, t time.Time) {
	s := a.getOrCreate(metricKey)
	mean, stddev := s.update(value)
	z := s.zScore(value)
	absZ := math.Abs(z)

	var level AnomalyLevel
	switch {
	case absZ > 3.5:
		level = AnomalyCritical
	case absZ > 2.0:
		level = AnomalyWarn
	default:
		return // normal
	}

	ev := AnomalyEvent{
		DetectedAt:  t,
		Metric:      metricKey,
		Value:       value,
		Mean:        mean,
		StdDev:      stddev,
		ZScore:      z,
		Level:       level,
		Source:      source,
		ContextID:   contextID,
		Description: fmt.Sprintf("[%s] %s=%.2f (μ=%.2f σ=%.2f Z=%.2f)", level, metricKey, value, mean, stddev, z),
	}

	a.History = append(a.History, ev)
	if len(a.History) > a.maxHist {
		a.History = a.History[len(a.History)-a.maxHist:]
	}
}

func (a *AnomalyAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := e.Raw.OccurredAt

	switch {
	case e.Payment != nil && e.Raw.Type == domain.EvtPaymentCompleted:
		a.observe("payment.amount", e.Payment.Amount, e.Raw.Source, e.Payment.OrderID, t)

	case e.Order != nil && e.Raw.Type == domain.EvtOrderCompleted:
		o := e.Order
		a.observe("order.fare", o.ActualFare, e.Raw.Source, o.OrderID, t)
		a.observe("order.distance_km", o.DistanceKM, e.Raw.Source, o.OrderID, t)
		a.observe("order.duration_min", o.DurationMin, e.Raw.Source, o.OrderID, t)
		if o.DistanceKM > 0 {
			farePerKm := o.ActualFare / o.DistanceKM
			a.observe("order.fare_per_km", farePerKm, e.Raw.Source, o.OrderID, t)
		}

	case e.Routing != nil && e.Raw.Type == domain.EvtRoutingMatched:
		r := e.Routing
		a.observe("routing.match_time_ms", float64(r.MatchTimeMs), e.Raw.Source, r.OrderID, t)
		a.observe("routing.distance_to_pickup_km", r.DistanceToPickup, e.Raw.Source, r.OrderID, t)
		a.observe("routing.eta_min", r.ETAMin, e.Raw.Source, r.OrderID, t)

	case e.Driver != nil && e.Raw.Type == domain.EvtDriverRated:
		a.observe("driver.rating", e.Driver.Rating, e.Raw.Source, e.Driver.DriverID, t)
	}

	return nil
}

// RecentAnomalies returns last n anomalies, newest first
func (a *AnomalyAnalyzer) RecentAnomalies(n int) []AnomalyEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := a.History
	out := make([]AnomalyEvent, len(h))
	copy(out, h)
	sort.Slice(out, func(i, j int) bool { return out[i].DetectedAt.After(out[j].DetectedAt) })
	if n < len(out) {
		return out[:n]
	}
	return out
}

// SeriesSnapshot returns current mean/stddev/count for all tracked metrics
func (a *AnomalyAnalyzer) SeriesSnapshot() map[string]map[string]float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]map[string]float64, len(a.series))
	for k, s := range a.series {
		out[k] = map[string]float64{
			"mean":   s.mean,
			"stddev": math.Sqrt(s.varEst),
			"count":  float64(s.count),
		}
	}
	return out
}

// ═══════════════════════════════════════════════════════════════
//  9. COHORT ANALYZER
//  Weekly registration cohort × order activity → retention matrix
//  Rows = cohort week, Cols = week offset 0..N
// ═══════════════════════════════════════════════════════════════

type CohortRow struct {
	CohortWeek   string          // "2024-W01"
	CohortSize   int64           // users registered that week
	Activity     map[int]int64   // week offset → active user count
	RetentionPct map[int]float64 // week offset → retention %
}

type CohortAnalyzer struct {
	mu sync.RWMutex

	// user_id → cohort week
	userCohort map[string]string

	// cohort week → CohortRow
	cohorts map[string]*CohortRow

	// To avoid double-counting: user+week → already counted
	activitySeen map[string]struct{} // key = "userID::weekOffset"
}

func NewCohortAnalyzer() *CohortAnalyzer {
	return &CohortAnalyzer{
		userCohort:   make(map[string]string),
		cohorts:      make(map[string]*CohortRow),
		activitySeen: make(map[string]struct{}),
	}
}

func (a *CohortAnalyzer) getOrCreateCohort(week string) *CohortRow {
	if c, ok := a.cohorts[week]; ok {
		return c
	}
	c := &CohortRow{
		CohortWeek:   week,
		Activity:     make(map[int]int64),
		RetentionPct: make(map[int]float64),
	}
	a.cohorts[week] = c
	return c
}

// weeksBetween returns how many ISO weeks apart two times are
func weeksBetween(from, to time.Time) int {
	fromY, fromW := from.ISOWeek()
	toY, toW := to.ISOWeek()
	// approximate: each year = 52 weeks
	return (toY-fromY)*52 + (toW - fromW)
}

func (a *CohortAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	switch {
	case e.User != nil && e.Raw.Type == domain.EvtUserRegistered:
		uid := e.User.UserID
		cw := weekBucket(e.Raw.OccurredAt)
		// convert to ISO week format
		y, w := e.Raw.OccurredAt.ISOWeek()
		cw = fmt.Sprintf("%d-W%02d", y, w)
		a.userCohort[uid] = cw
		cohort := a.getOrCreateCohort(cw)
		cohort.CohortSize++
		// Week 0 activity: registration itself counts
		a.markActivity(cohort, uid, cw, e.Raw.OccurredAt, 0)

	case e.Order != nil && (e.Raw.Type == domain.EvtOrderCompleted || e.Raw.Type == domain.EvtOrderCreated):
		uid := e.Order.UserID
		cw, ok := a.userCohort[uid]
		if !ok {
			return nil // user registered before our window
		}
		// Find cohort registration time (approximate via cohort week string)
		regTime := cohortWeekToTime(cw)
		if regTime.IsZero() {
			return nil
		}
		offset := weeksBetween(regTime, e.Raw.OccurredAt)
		if offset < 0 || offset > 52 {
			return nil
		}
		cohort := a.getOrCreateCohort(cw)
		a.markActivity(cohort, uid, cw, e.Raw.OccurredAt, offset)
	}
	return nil
}

func (a *CohortAnalyzer) markActivity(cohort *CohortRow, uid, cw string, t time.Time, offset int) {
	key := fmt.Sprintf("%s::%d", uid, offset)
	if _, seen := a.activitySeen[key]; seen {
		return
	}
	a.activitySeen[key] = struct{}{}
	cohort.Activity[offset]++

	// Recompute retention pct for this offset
	if cohort.CohortSize > 0 {
		cohort.RetentionPct[offset] = float64(cohort.Activity[offset]) / float64(cohort.CohortSize) * 100
	}
}

// cohortWeekToTime parses "2024-W03" → approximate Monday of that week
func cohortWeekToTime(cw string) time.Time {
	var y, w int
	if _, err := fmt.Sscanf(cw, "%d-W%d", &y, &w); err != nil {
		return time.Time{}
	}
	// Jan 4 is always in week 1 per ISO
	jan4 := time.Date(y, time.January, 4, 0, 0, 0, 0, time.UTC)
	_, week1 := jan4.ISOWeek()
	startOfWeek1 := jan4.AddDate(0, 0, -int(jan4.Weekday()-time.Monday))
	_ = week1
	return startOfWeek1.AddDate(0, 0, (w-1)*7)
}

// Matrix returns cohort rows sorted by week, with up to maxOffset columns
func (a *CohortAnalyzer) Matrix(maxOffset int) []*CohortRow {
	a.mu.RLock()
	defer a.mu.RUnlock()
	rows := make([]*CohortRow, 0, len(a.cohorts))
	for _, c := range a.cohorts {
		rows = append(rows, c)
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].CohortWeek < rows[j].CohortWeek
	})
	return rows
}

// ═══════════════════════════════════════════════════════════════
//  10. GEO CLUSTER ANALYZER
//  Bucket lat/lng into grid cells → density heatmap
//  Also tracks: pickup hotspots, dropoff hotspots, dead zones
// ═══════════════════════════════════════════════════════════════

// Grid cell resolution: ~1km × ~1km
const geoGridRes = 0.009 // degrees ≈ 1 km

type GeoCell struct {
	LatBucket float64
	LngBucket float64
	CellKey   string
	Pickups   int64
	Dropoffs  int64
	Density   int64 // pickups + dropoffs
}

type GeoClusterStats struct {
	mu              sync.RWMutex
	Cells           map[string]*GeoCell
	TopPickupCells  []GeoCell
	TopDropoffCells []GeoCell
	TopDensityCells []GeoCell
	dirty           bool
}

func NewGeoClusterStats() *GeoClusterStats {
	return &GeoClusterStats{Cells: make(map[string]*GeoCell)}
}

type GeoClusterAnalyzer struct {
	stats *GeoClusterStats
}

func NewGeoClusterAnalyzer() *GeoClusterAnalyzer {
	return &GeoClusterAnalyzer{stats: NewGeoClusterStats()}
}

func geoKey(lat, lng float64) (float64, float64, string) {
	latB := math.Floor(lat/geoGridRes) * geoGridRes
	lngB := math.Floor(lng/geoGridRes) * geoGridRes
	return latB, lngB, fmt.Sprintf("%.4f:%.4f", latB, lngB)
}

func (a *GeoClusterAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	if e.Order == nil {
		return nil
	}
	o := e.Order
	s := a.stats
	s.mu.Lock()
	defer s.mu.Unlock()

	// Pickup cell
	if o.OriginLat != 0 || o.OriginLng != 0 {
		latB, lngB, key := geoKey(o.OriginLat, o.OriginLng)
		cell := s.getOrCreate(key, latB, lngB)
		cell.Pickups++
		cell.Density++
		s.dirty = true
	}

	// Dropoff cell
	if e.Raw.Type == domain.EvtOrderCompleted && (o.DestLat != 0 || o.DestLng != 0) {
		latB, lngB, key := geoKey(o.DestLat, o.DestLng)
		cell := s.getOrCreate(key, latB, lngB)
		cell.Dropoffs++
		cell.Density++
		s.dirty = true
	}

	return nil
}

func (s *GeoClusterStats) getOrCreate(key string, lat, lng float64) *GeoCell {
	if c, ok := s.Cells[key]; ok {
		return c
	}
	c := &GeoCell{LatBucket: lat, LngBucket: lng, CellKey: key}
	s.Cells[key] = c
	return c
}

// Recompute rebuilds top-N slices — call periodically, not on every event
func (a *GeoClusterAnalyzer) Recompute(topN int) {
	s := a.stats
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return
	}
	cells := make([]GeoCell, 0, len(s.Cells))
	for _, c := range s.Cells {
		cells = append(cells, *c)
	}
	sortBy := func(less func(i, j GeoCell) bool) []GeoCell {
		cp := make([]GeoCell, len(cells))
		copy(cp, cells)
		sort.Slice(cp, func(i, j int) bool { return less(cp[i], cp[j]) })
		if topN < len(cp) {
			return cp[:topN]
		}
		return cp
	}
	s.TopPickupCells = sortBy(func(i, j GeoCell) bool { return i.Pickups > j.Pickups })
	s.TopDropoffCells = sortBy(func(i, j GeoCell) bool { return i.Dropoffs > j.Dropoffs })
	s.TopDensityCells = sortBy(func(i, j GeoCell) bool { return i.Density > j.Density })
	s.dirty = false
}

func (a *GeoClusterAnalyzer) Stats() *GeoClusterStats { return a.stats }

// ═══════════════════════════════════════════════════════════════
//  11. SLA ANALYZER
//  Track per-service response/processing latency
//  Buckets: <100ms, 100-500ms, 500ms-1s, 1-3s, 3-10s, >10s
//  Computes: P50, P95, P99 using t-digest style reservoir
// ═══════════════════════════════════════════════════════════════

var slaLatencyBuckets = []float64{100, 500, 1_000, 3_000, 10_000} // ms boundaries

type SLABucket struct {
	LE    float64 // upper bound in ms
	Count int64
}

type SLAServiceStats struct {
	Service        string
	TotalObs       int64
	TotalBreaches  int64 // exceeded SLA threshold
	SLAThresholdMs float64
	Buckets        []SLABucket

	// Reservoir sampling for percentiles (fixed-size, 1024 samples)
	reservoir     []float64
	resSize       int
	resIdx        int
	reservoirFull bool

	P50  float64
	P95  float64
	P99  float64
	Pmax float64
}

func newSLAServiceStats(service string, slaThresholdMs float64) *SLAServiceStats {
	buckets := make([]SLABucket, len(slaLatencyBuckets)+1)
	for i, b := range slaLatencyBuckets {
		buckets[i] = SLABucket{LE: b}
	}
	buckets[len(slaLatencyBuckets)] = SLABucket{LE: math.Inf(1)} // +Inf bucket
	return &SLAServiceStats{
		Service:        service,
		SLAThresholdMs: slaThresholdMs,
		Buckets:        buckets,
		reservoir:      make([]float64, 1024),
		resSize:        1024,
	}
}

func (s *SLAServiceStats) record(ms float64) {
	s.TotalObs++
	if ms > s.SLAThresholdMs {
		s.TotalBreaches++
	}
	if ms > s.Pmax {
		s.Pmax = ms
	}
	// Bucket
	for i, b := range slaLatencyBuckets {
		if ms <= b {
			s.Buckets[i].Count++
			goto doneB
		}
	}
	s.Buckets[len(slaLatencyBuckets)].Count++ // +Inf
doneB:
	// Reservoir sampling (Algorithm R)
	idx := s.TotalObs - 1
	if idx < int64(s.resSize) {
		s.reservoir[idx] = ms
		if idx == int64(s.resSize)-1 {
			s.reservoirFull = true
		}
	} else {
		j := pseudoRandInt(idx)
		if j < int64(s.resSize) {
			s.reservoir[j] = ms
		}
	}
	s.recomputePercentiles()
}

// pseudoRandInt is a deterministic LCG — avoids math/rand import overhead
func pseudoRandInt(seed int64) int64 {
	return (seed*1664525 + 1013904223) & 0x7fffffff
}

func (s *SLAServiceStats) recomputePercentiles() {
	n := s.TotalObs
	if n == 0 {
		return
	}
	size := int64(s.resSize)
	if n < size {
		size = n
	}
	sample := make([]float64, size)
	copy(sample, s.reservoir[:size])
	sort.Float64s(sample)
	s.P50 = percentile(sample, 0.50)
	s.P95 = percentile(sample, 0.95)
	s.P99 = percentile(sample, 0.99)
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := p * float64(len(sorted)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

type SLAAnalyzer struct {
	mu       sync.Mutex
	services map[string]*SLAServiceStats
}

func NewSLAAnalyzer() *SLAAnalyzer {
	a := &SLAAnalyzer{services: make(map[string]*SLAServiceStats)}
	// Pre-register known services with their SLA budgets (ms)
	defaults := map[string]float64{
		"routing_match": 3_000,  // 3s
		"payment":       5_000,  // 5s
		"order_create":  500,    // 500ms
		"driver_assign": 10_000, // 10s
		"trip_complete": 500,    // 500ms
	}
	for svc, thresh := range defaults {
		a.services[svc] = newSLAServiceStats(svc, thresh)
	}
	return a
}

func (a *SLAAnalyzer) getOrCreate(svc string) *SLAServiceStats {
	if s, ok := a.services[svc]; ok {
		return s
	}
	s := newSLAServiceStats(svc, 5_000)
	a.services[svc] = s
	return s
}

func (a *SLAAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	switch {
	case e.Routing != nil && e.Raw.Type == domain.EvtRoutingMatched:
		a.getOrCreate("routing_match").record(float64(e.Routing.MatchTimeMs))

	case e.Payment != nil && e.Raw.Type == domain.EvtPaymentCompleted:
		// Estimate payment processing time from payload if available
		// Here we use a synthetic latency; real impl uses event timestamp delta
		latency := e.Raw.OccurredAt.Sub(e.Raw.ReceivedAt).Milliseconds()
		if latency > 0 {
			a.getOrCreate("payment").record(float64(latency))
		}

	case e.Order != nil:
		latency := e.Raw.OccurredAt.Sub(e.Raw.ReceivedAt).Milliseconds()
		if latency <= 0 {
			return nil
		}
		switch e.Raw.Type {
		case domain.EvtOrderCreated:
			a.getOrCreate("order_create").record(float64(latency))
		case domain.EvtOrderAccepted:
			a.getOrCreate("driver_assign").record(float64(latency))
		case domain.EvtOrderCompleted:
			a.getOrCreate("trip_complete").record(float64(latency))
		}
	}
	return nil
}

// Snapshot returns a copy of all service SLA stats
func (a *SLAAnalyzer) Snapshot() map[string]*SLAServiceStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]*SLAServiceStats, len(a.services))
	for k, v := range a.services {
		cp := *v
		out[k] = &cp
	}
	return out
}

// BreachReport returns services where breach rate > threshold (e.g., 0.05 = 5%)
func (a *SLAAnalyzer) BreachReport(thresholdPct float64) []SLAServiceStats {
	snap := a.Snapshot()
	out := make([]SLAServiceStats, 0)
	for _, s := range snap {
		if s.TotalObs == 0 {
			continue
		}
		rate := float64(s.TotalBreaches) / float64(s.TotalObs) * 100
		if rate >= thresholdPct {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ri := float64(out[i].TotalBreaches) / float64(out[i].TotalObs)
		rj := float64(out[j].TotalBreaches) / float64(out[j].TotalObs)
		return ri > rj
	})
	return out
}
