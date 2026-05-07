package analytics

// analyzers_elite2.go
//
//  16. KPIStreamAnalyzer   — tumbling + sliding window real-time KPI engine
//                            configurable windows, live deltas, trend direction
//  17. CorrelationAnalyzer — cross-service event causal chain detection
//                            lag correlation, Granger-style leading indicators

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
//  16. KPI STREAM ANALYZER
//  Real-time KPI engine with:
//    - Tumbling windows (fixed non-overlapping: 1m, 5m, 1h)
//    - Sliding windows (rolling last N minutes)
//    - Live delta vs previous window
//    - Trend direction (up / down / flat)
//    - Rate-of-change alerts
// ═══════════════════════════════════════════════════════════════

type WindowSize struct {
	Label    string
	Duration time.Duration
}

var DefaultWindows = []WindowSize{
	{"1m", time.Minute},
	{"5m", 5 * time.Minute},
	{"15m", 15 * time.Minute},
	{"1h", time.Hour},
	{"24h", 24 * time.Hour},
}

// KPIMetric is what we measure
type KPIMetricID string

const (
	KPIOrdersCreated   KPIMetricID = "orders_created"
	KPIOrdersCompleted KPIMetricID = "orders_completed"
	KPIOrdersCancelled KPIMetricID = "orders_cancelled"
	KPIRevenue         KPIMetricID = "revenue"
	KPIAvgFare         KPIMetricID = "avg_fare"
	KPIDriversOnline   KPIMetricID = "drivers_online"
	KPIMatchRate       KPIMetricID = "match_rate"
	KPIAvgMatchTimeMs  KPIMetricID = "avg_match_time_ms"
	KPIRefunds         KPIMetricID = "refunds"
	KPICouponsUsed     KPIMetricID = "coupons_used"
	KPIFraudCases      KPIMetricID = "fraud_cases"
	KPILeakageAmount   KPIMetricID = "leakage_amount"
)

// timestampedSample is a single observation stored in a ring-buffer
type timestampedSample struct {
	At    time.Time
	Value float64
}

// ringBuffer is a fixed-capacity circular buffer of timestampedSamples
type ringBuffer struct {
	buf  []timestampedSample
	head int
	size int
	cap_ int
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{buf: make([]timestampedSample, capacity), cap_: capacity}
}

func (r *ringBuffer) push(s timestampedSample) {
	r.buf[r.head%r.cap_] = s
	r.head++
	if r.size < r.cap_ {
		r.size++
	}
}

// windowSlice returns all samples within [now-window, now]
func (r *ringBuffer) windowSlice(now time.Time, window time.Duration) []timestampedSample {
	cutoff := now.Add(-window)
	out := make([]timestampedSample, 0, r.size)
	n := r.size
	start := r.head - n
	if start < 0 {
		start = 0
	}
	for i := start; i < r.head; i++ {
		s := r.buf[i%r.cap_]
		if !s.At.Before(cutoff) {
			out = append(out, s)
		}
	}
	return out
}

// KPIWindowResult is the result for one metric in one window
type KPIWindowResult struct {
	MetricID   KPIMetricID
	Window     string
	Count      int64
	Sum        float64
	Avg        float64
	Min        float64
	Max        float64
	Delta      float64 // vs previous window: +/- absolute
	DeltaPct   float64 // vs previous window: +/- percent
	TrendDir   string  // "up" | "down" | "flat"
	RatePerMin float64
	Alert      string // non-empty if anomalous
}

// metricStream holds per-metric ring buffer + prev-window snapshot
type metricStream struct {
	id      KPIMetricID
	samples *ringBuffer
	// Previous window sums keyed by window label → sum at last snapshot
	prevSum   map[string]float64
	prevCount map[string]int64
	lastSnap  time.Time
}

func newMetricStream(id KPIMetricID) *metricStream {
	return &metricStream{
		id:        id,
		samples:   newRingBuffer(100_000),
		prevSum:   make(map[string]float64),
		prevCount: make(map[string]int64),
	}
}

func (s *metricStream) record(value float64, at time.Time) {
	s.samples.push(timestampedSample{At: at, Value: value})
}

func (s *metricStream) compute(w WindowSize, now time.Time) KPIWindowResult {
	slice := s.samples.windowSlice(now, w.Duration)
	res := KPIWindowResult{
		MetricID: s.id,
		Window:   w.Label,
		Min:      math.MaxFloat64,
		Max:      -math.MaxFloat64,
	}
	if len(slice) == 0 {
		res.Min = 0
		res.Max = 0
		return res
	}
	for _, sp := range slice {
		res.Count++
		res.Sum += sp.Value
		if sp.Value < res.Min {
			res.Min = sp.Value
		}
		if sp.Value > res.Max {
			res.Max = sp.Value
		}
	}
	if res.Count > 0 {
		res.Avg = res.Sum / float64(res.Count)
	}
	durMin := w.Duration.Minutes()
	if durMin > 0 {
		res.RatePerMin = float64(res.Count) / durMin
	}

	// Delta vs previous window
	prev := s.prevSum[w.Label]
	prevCnt := s.prevCount[w.Label]
	res.Delta = res.Sum - prev
	if prev > 0 {
		res.DeltaPct = (res.Sum - prev) / prev * 100
	}
	_ = prevCnt

	// Trend direction
	switch {
	case res.DeltaPct > 5:
		res.TrendDir = "up"
	case res.DeltaPct < -5:
		res.TrendDir = "down"
	default:
		res.TrendDir = "flat"
	}

	// Snapshot for next comparison
	s.prevSum[w.Label] = res.Sum
	s.prevCount[w.Label] = res.Count

	return res
}

// KPIStreamAnalyzer manages all metric streams
type KPIStreamAnalyzer struct {
	mu      sync.RWMutex
	streams map[KPIMetricID]*metricStream
	windows []WindowSize

	// Alert thresholds: metric → (window → max delta pct)
	alertThresholds map[KPIMetricID]map[string]float64

	// Snapshot cache: refreshed on demand
	lastSnapshot map[KPIMetricID][]KPIWindowResult
	snapshotAt   time.Time
	snapshotTTL  time.Duration

	// Gauge values (point-in-time, not time-series)
	gauges map[KPIMetricID]float64
}

func NewKPIStreamAnalyzer() *KPIStreamAnalyzer {
	k := &KPIStreamAnalyzer{
		streams:      make(map[KPIMetricID]*metricStream),
		windows:      DefaultWindows,
		lastSnapshot: make(map[KPIMetricID][]KPIWindowResult),
		snapshotTTL:  5 * time.Second,
		gauges:       make(map[KPIMetricID]float64),
		alertThresholds: map[KPIMetricID]map[string]float64{
			KPIOrdersCancelled: {"5m": 50, "1h": 30},
			KPIRefunds:         {"1h": 40},
			KPIFraudCases:      {"1h": 100},
			KPILeakageAmount:   {"1h": 50},
		},
	}
	for _, id := range []KPIMetricID{
		KPIOrdersCreated, KPIOrdersCompleted, KPIOrdersCancelled,
		KPIRevenue, KPIAvgFare, KPIDriversOnline, KPIMatchRate,
		KPIAvgMatchTimeMs, KPIRefunds, KPICouponsUsed, KPIFraudCases, KPILeakageAmount,
	} {
		k.streams[id] = newMetricStream(id)
	}
	return k
}

func (k *KPIStreamAnalyzer) record(id KPIMetricID, value float64, at time.Time) {
	if s, ok := k.streams[id]; ok {
		s.record(value, at)
	}
}

func (k *KPIStreamAnalyzer) setGauge(id KPIMetricID, value float64) {
	k.gauges[id] = value
}

func (k *KPIStreamAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := e.Raw.OccurredAt

	switch {
	case e.Order != nil:
		switch e.Raw.Type {
		case domain.EvtOrderCreated:
			k.record(KPIOrdersCreated, 1, t)
		case domain.EvtOrderCompleted:
			k.record(KPIOrdersCompleted, 1, t)
			k.record(KPIAvgFare, e.Order.ActualFare, t)
			k.record(KPIRevenue, e.Order.ActualFare, t)
		case domain.EvtOrderCancelled:
			k.record(KPIOrdersCancelled, 1, t)
		}

	case e.Payment != nil:
		if e.Raw.Type == domain.EvtPaymentCompleted {
			k.record(KPIRevenue, e.Payment.Amount, t)
		}
		if e.Raw.Type == domain.EvtPaymentRefunded {
			k.record(KPIRefunds, e.Payment.RefundAmount, t)
		}

	case e.Driver != nil:
		if e.Raw.Type == domain.EvtDriverOnline {
			k.gauges[KPIDriversOnline]++
		}
		if e.Raw.Type == domain.EvtDriverOffline {
			k.gauges[KPIDriversOnline] = math.Max(0, k.gauges[KPIDriversOnline]-1)
		}
		k.record(KPIDriversOnline, k.gauges[KPIDriversOnline], t)

	case e.Routing != nil:
		if e.Raw.Type == domain.EvtRoutingMatched {
			k.record(KPIAvgMatchTimeMs, float64(e.Routing.MatchTimeMs), t)
		}

	case e.Coupon != nil:
		if e.Raw.Type == domain.EvtCouponApplied || e.Raw.Type == domain.EvtUserCouponUsed {
			k.record(KPICouponsUsed, 1, t)
		}
	}
	return nil
}

// RecordFraudCase called by engine when FraudAnalyzer emits a case
func (k *KPIStreamAnalyzer) RecordFraudCase(at time.Time) {
	k.mu.Lock()
	k.record(KPIFraudCases, 1, at)
	k.mu.Unlock()
}

// RecordLeakage called by engine when LeakageAnalyzer emits an event
func (k *KPIStreamAnalyzer) RecordLeakage(amount float64, at time.Time) {
	k.mu.Lock()
	k.record(KPILeakageAmount, amount, at)
	k.mu.Unlock()
}

// Snapshot computes all metric × window results (cached, TTL 5s)
func (k *KPIStreamAnalyzer) Snapshot(now time.Time) map[KPIMetricID][]KPIWindowResult {
	k.mu.Lock()
	defer k.mu.Unlock()

	if now.Sub(k.snapshotAt) < k.snapshotTTL {
		return k.lastSnapshot
	}

	out := make(map[KPIMetricID][]KPIWindowResult, len(k.streams))
	for id, s := range k.streams {
		results := make([]KPIWindowResult, len(k.windows))
		for i, w := range k.windows {
			r := s.compute(w, now)
			// Apply alert thresholds
			if thresholds, ok := k.alertThresholds[id]; ok {
				if maxDelta, ok2 := thresholds[w.Label]; ok2 {
					if math.Abs(r.DeltaPct) > maxDelta {
						r.Alert = fmt.Sprintf("%.1f%% change in %s window", r.DeltaPct, w.Label)
					}
				}
			}
			results[i] = r
		}
		out[id] = results
	}
	k.lastSnapshot = out
	k.snapshotAt = now
	return out
}

// LiveDashboard returns a compact flat view for a specific window
func (k *KPIStreamAnalyzer) LiveDashboard(windowLabel string, now time.Time) []KPIWindowResult {
	snap := k.Snapshot(now)
	out := make([]KPIWindowResult, 0, len(snap))
	for _, results := range snap {
		for _, r := range results {
			if r.Window == windowLabel {
				out = append(out, r)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return string(out[i].MetricID) < string(out[j].MetricID)
	})
	return out
}

// ═══════════════════════════════════════════════════════════════
//  17. CORRELATION ANALYZER
//  Cross-service event chain detection:
//    - Pearson correlation between metric time series
//    - Lag correlation: does metric A lead metric B by N minutes?
//    - Auto-detect causal chains (e.g., surge → cancel_rate spike)
//    - Granger-style: past values of A improve prediction of B
// ═══════════════════════════════════════════════════════════════

// corrSeries stores a fixed-size hourly bucketed time series for correlation
type corrSeries struct {
	Label  string
	points map[string]float64 // hour-bucket → accumulated value
	order  []string           // sorted hour-buckets
	maxLen int
}

func newCorrSeries(label string, maxLen int) *corrSeries {
	return &corrSeries{Label: label, points: make(map[string]float64), maxLen: maxLen}
}

func (c *corrSeries) add(t time.Time, value float64) {
	key := hourBucket(t)
	c.points[key] += value
	// Maintain sorted order slice
	found := false
	for _, k := range c.order {
		if k == key {
			found = true
			break
		}
	}
	if !found {
		c.order = append(c.order, key)
		sort.Strings(c.order)
		if len(c.order) > c.maxLen {
			oldest := c.order[0]
			c.order = c.order[1:]
			delete(c.points, oldest)
		}
	}
}

// vector returns ordered float64 slice
func (c *corrSeries) vector() []float64 {
	v := make([]float64, len(c.order))
	for i, k := range c.order {
		v[i] = c.points[k]
	}
	return v
}

// PearsonCorrelation computes Pearson r between two same-length vectors
func pearson(x, y []float64) float64 {
	n := math.Min(float64(len(x)), float64(len(y)))
	if n < 3 {
		return 0
	}
	ni := int(n)
	x = x[len(x)-ni:]
	y = y[len(y)-ni:]

	mx, my := mean(x), mean(y)
	num, dx2, dy2 := 0.0, 0.0, 0.0
	for i := 0; i < ni; i++ {
		dx := x[i] - mx
		dy := y[i] - my
		num += dx * dy
		dx2 += dx * dx
		dy2 += dy * dy
	}
	denom := math.Sqrt(dx2 * dy2)
	if denom < 1e-10 {
		return 0
	}
	return num / denom
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// lagCorrelation computes Pearson r for X lagged by `lag` steps vs Y
func lagCorrelation(x, y []float64, lag int) float64 {
	if lag < 0 || lag >= len(x) || lag >= len(y) {
		return 0
	}
	return pearson(x[:len(x)-lag], y[lag:])
}

// CorrelationResult represents a pairwise correlation finding
type CorrelationResult struct {
	SeriesA        string
	SeriesB        string
	PearsonR       float64
	LagHours       int    // 0 means concurrent; >0 means A leads B by LagHours
	Strength       string // "none" | "weak" | "moderate" | "strong" | "very_strong"
	Direction      string // "positive" | "negative"
	Interpretation string
}

// CausalChain represents a detected sequence of causally-linked events
type CausalChain struct {
	ID         string
	Steps      []CausalStep
	Confidence float64
	LastSeenAt time.Time
}

type CausalStep struct {
	EventType  domain.EventType
	Source     domain.EventSource
	FollowedBy domain.EventType
	AvgLagMs   float64
	Count      int64
}

type CorrelationAnalyzer struct {
	mu         sync.RWMutex
	series     map[string]*corrSeries
	maxBuckets int

	// Causal chain tracking: precedingEventType → map[followingEventType]→ lagList
	chainEdges map[domain.EventType]map[domain.EventType]*lagAccumulator

	// Last event per trace_id for lag computation
	traceLastEvent map[string]traceEvent

	// Cached correlation matrix
	cachedCorr  []CorrelationResult
	cachedAt    time.Time
	cacheMinAge time.Duration
}

type traceEvent struct {
	EventType domain.EventType
	Source    domain.EventSource
	At        time.Time
}

type lagAccumulator struct {
	count    int64
	totalMs  float64
	maxLagMs float64
	minLagMs float64
}

func (l *lagAccumulator) add(lagMs float64) {
	l.count++
	l.totalMs += lagMs
	if l.maxLagMs == 0 || lagMs > l.maxLagMs {
		l.maxLagMs = lagMs
	}
	if l.minLagMs == 0 || lagMs < l.minLagMs {
		l.minLagMs = lagMs
	}
}

func (l *lagAccumulator) avg() float64 {
	if l.count == 0 {
		return 0
	}
	return l.totalMs / float64(l.count)
}

func NewCorrelationAnalyzer() *CorrelationAnalyzer {
	ca := &CorrelationAnalyzer{
		series:         make(map[string]*corrSeries),
		maxBuckets:     168, // 7 days × 24h
		chainEdges:     make(map[domain.EventType]map[domain.EventType]*lagAccumulator),
		traceLastEvent: make(map[string]traceEvent),
		cacheMinAge:    5 * time.Minute,
	}
	// Pre-create series for key metrics
	for _, label := range []string{
		"orders_created", "orders_completed", "orders_cancelled",
		"drivers_online", "routing_no_driver", "payment_failed",
		"coupons_applied", "refunds", "fraud_cases",
	} {
		ca.series[label] = newCorrSeries(label, ca.maxBuckets)
	}
	return ca
}

func (a *CorrelationAnalyzer) getOrCreateSeries(label string) *corrSeries {
	if s, ok := a.series[label]; ok {
		return s
	}
	s := newCorrSeries(label, a.maxBuckets)
	a.series[label] = s
	return s
}

func (a *CorrelationAnalyzer) Handle(_ context.Context, e *ingestion.ParsedEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := e.Raw.OccurredAt

	// ── Feed time series ───────────────────────────
	switch e.Raw.Type {
	case domain.EvtOrderCreated:
		a.getOrCreateSeries("orders_created").add(t, 1)
	case domain.EvtOrderCompleted:
		a.getOrCreateSeries("orders_completed").add(t, 1)
		if e.Order != nil {
			a.getOrCreateSeries("revenue").add(t, e.Order.ActualFare)
		}
	case domain.EvtOrderCancelled:
		a.getOrCreateSeries("orders_cancelled").add(t, 1)
	case domain.EvtDriverOnline:
		a.getOrCreateSeries("drivers_online").add(t, 1)
	case domain.EvtDriverOffline:
		a.getOrCreateSeries("drivers_online").add(t, -1)
	case domain.EvtRoutingNoDriver:
		a.getOrCreateSeries("routing_no_driver").add(t, 1)
	case domain.EvtPaymentFailed:
		a.getOrCreateSeries("payment_failed").add(t, 1)
	case domain.EvtCouponApplied, domain.EvtUserCouponUsed:
		a.getOrCreateSeries("coupons_applied").add(t, 1)
	case domain.EvtPaymentRefunded:
		a.getOrCreateSeries("refunds").add(t, 1)
	}

	// ── Causal chain edge tracking ─────────────────
	// For events with a trace_id, record what follows what
	if e.Raw.TraceID != "" {
		prev, hasPrev := a.traceLastEvent[e.Raw.TraceID]
		if hasPrev && prev.EventType != e.Raw.Type {
			lagMs := float64(t.Sub(prev.At).Milliseconds())
			if lagMs > 0 && lagMs < 300_000 { // ignore gaps > 5 min
				if a.chainEdges[prev.EventType] == nil {
					a.chainEdges[prev.EventType] = make(map[domain.EventType]*lagAccumulator)
				}
				if a.chainEdges[prev.EventType][e.Raw.Type] == nil {
					a.chainEdges[prev.EventType][e.Raw.Type] = &lagAccumulator{}
				}
				a.chainEdges[prev.EventType][e.Raw.Type].add(lagMs)
			}
		}
		a.traceLastEvent[e.Raw.TraceID] = traceEvent{
			EventType: e.Raw.Type,
			Source:    e.Raw.Source,
			At:        t,
		}
	}

	return nil
}

// CorrelationMatrix computes all-pairs Pearson r + lag correlations
// Result is cached for cacheMinAge to avoid repeated O(n²) computation
func (a *CorrelationAnalyzer) CorrelationMatrix(now time.Time) []CorrelationResult {
	a.mu.Lock()
	defer a.mu.Unlock()

	if now.Sub(a.cachedAt) < a.cacheMinAge && len(a.cachedCorr) > 0 {
		return a.cachedCorr
	}

	labels := make([]string, 0, len(a.series))
	vecs := make(map[string][]float64)
	for label, s := range a.series {
		v := s.vector()
		if len(v) >= 6 {
			labels = append(labels, label)
			vecs[label] = v
		}
	}
	sort.Strings(labels)

	results := make([]CorrelationResult, 0)
	for i := 0; i < len(labels); i++ {
		for j := i + 1; j < len(labels); j++ {
			la, lb := labels[i], labels[j]
			va, vb := vecs[la], vecs[lb]

			// Concurrent correlation
			r0 := pearson(va, vb)

			// Lag correlation: try lags 1..6 hours, find max |r|
			bestLag := 0
			bestR := r0
			for lag := 1; lag <= 6; lag++ {
				rLag := lagCorrelation(va, vb, lag)
				if math.Abs(rLag) > math.Abs(bestR) {
					bestR = rLag
					bestLag = lag
				}
			}

			absR := math.Abs(bestR)
			strength := "none"
			switch {
			case absR >= 0.8:
				strength = "very_strong"
			case absR >= 0.6:
				strength = "strong"
			case absR >= 0.4:
				strength = "moderate"
			case absR >= 0.2:
				strength = "weak"
			}
			if strength == "none" {
				continue // skip noise
			}

			direction := "positive"
			if bestR < 0 {
				direction = "negative"
			}

			interp := interpCorrelation(la, lb, bestR, bestLag)
			results = append(results, CorrelationResult{
				SeriesA:        la,
				SeriesB:        lb,
				PearsonR:       bestR,
				LagHours:       bestLag,
				Strength:       strength,
				Direction:      direction,
				Interpretation: interp,
			})
		}
	}

	// Sort: strongest first
	sort.Slice(results, func(i, j int) bool {
		return math.Abs(results[i].PearsonR) > math.Abs(results[j].PearsonR)
	})

	a.cachedCorr = results
	a.cachedAt = now
	return results
}

// interpCorrelation generates a human-readable interpretation
func interpCorrelation(a, b string, r float64, lag int) string {
	dir := "positively correlated with"
	if r < 0 {
		dir = "negatively correlated with"
	}
	lagStr := ""
	if lag > 0 {
		lagStr = fmt.Sprintf(" (%s leads %s by %dh)", a, b, lag)
	}
	return fmt.Sprintf("%s is %s %s (r=%.2f)%s", a, dir, b, r, lagStr)
}

// TopCausalChains returns the most frequent event sequences across trace IDs
func (a *CorrelationAnalyzer) TopCausalChains(minCount int64) []CausalChain {
	a.mu.RLock()
	defer a.mu.RUnlock()

	chains := make([]CausalChain, 0)
	for fromEvt, toMap := range a.chainEdges {
		for toEvt, accum := range toMap {
			if accum.count < minCount {
				continue
			}
			chain := CausalChain{
				ID:         fmt.Sprintf("%s→%s", fromEvt, toEvt),
				Confidence: math.Min(float64(accum.count)/1000.0, 1.0),
				Steps: []CausalStep{{
					EventType:  fromEvt,
					FollowedBy: toEvt,
					AvgLagMs:   accum.avg(),
					Count:      accum.count,
				}},
			}
			chains = append(chains, chain)
		}
	}

	sort.Slice(chains, func(i, j int) bool {
		return chains[i].Steps[0].Count > chains[j].Steps[0].Count
	})
	return chains
}

// LeadingIndicators finds series that most strongly lead a target series by 1+ hours
// Use case: "which metric predicts cancel_rate 2 hours ahead?"
func (a *CorrelationAnalyzer) LeadingIndicators(targetSeries string, maxLag int, now time.Time) []CorrelationResult {
	matrix := a.CorrelationMatrix(now)
	out := make([]CorrelationResult, 0)
	for _, r := range matrix {
		if (r.SeriesA == targetSeries || r.SeriesB == targetSeries) && r.LagHours > 0 {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return math.Abs(out[i].PearsonR) > math.Abs(out[j].PearsonR)
	})
	if maxLag < len(out) {
		return out[:maxLag]
	}
	return out
}
