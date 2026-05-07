package metrics

import (
	"sync"
	"time"
)

type Snapshot struct {
	Service          string           `json:"service"`
	GeneratedAt      time.Time        `json:"generated_at"`
	Counters         map[string]int64 `json:"counters"`
	LastObservedUnix map[string]int64 `json:"last_observed_unix"`
}

type BusinessMetrics struct {
	mu       sync.RWMutex
	service  string
	counters map[string]int64
	lastSeen map[string]int64
}

func New(service string) *BusinessMetrics {
	return &BusinessMetrics{service: service, counters: map[string]int64{}, lastSeen: map[string]int64{}}
}

func (m *BusinessMetrics) Inc(name string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counters[name]++
	m.lastSeen[name] = time.Now().Unix()
}

func (m *BusinessMetrics) ObserveAdminAction(action string) { m.Inc("admin_action_" + action) }
func (m *BusinessMetrics) ObserveControlPlaneCall()         { m.Inc("control_plane_calls_total") }
func (m *BusinessMetrics) ObservePublish()                  { m.Inc("events_published_total") }

func (m *BusinessMetrics) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	counters := make(map[string]int64, len(m.counters))
	last := make(map[string]int64, len(m.lastSeen))
	for k, v := range m.counters {
		counters[k] = v
	}
	for k, v := range m.lastSeen {
		last[k] = v
	}
	return Snapshot{Service: m.service, GeneratedAt: time.Now().UTC(), Counters: counters, LastObservedUnix: last}
}
