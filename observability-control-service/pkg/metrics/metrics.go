package metrics

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	_ "github.com/PlatformCore/libpackage/observability/metrics"
)

type BusinessMetrics struct {
	service  string
	mu       sync.RWMutex
	counters map[string]int64
	gauges   map[string]float64
	last     map[string]time.Time
}

func New(service string) *BusinessMetrics {
	if service == "" {
		service = "observability-service"
	}
	return &BusinessMetrics{service: service, counters: map[string]int64{}, gauges: map[string]float64{}, last: map[string]time.Time{}}
}

var Default = New("observability-service")

func Inc(name string)                { Default.Inc(name) }
func Add(name string, delta int64)   { Default.Add(name, delta) }
func Set(name string, value float64) { Default.Set(name, value) }

func (m *BusinessMetrics) Inc(name string) { m.Add(name, 1) }
func (m *BusinessMetrics) Add(name string, delta int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counters[name] += delta
	m.last[name] = time.Now().UTC()
}
func (m *BusinessMetrics) Set(name string, value float64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gauges[name] = value
	m.last[name] = time.Now().UTC()
}
func (m *BusinessMetrics) Snapshot() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{"service": m.service, "counters": m.counters, "gauges": m.gauges, "last": m.last}
}
func Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Default.Snapshot())
	}
}
