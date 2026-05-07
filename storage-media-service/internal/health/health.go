// Package health provides deep health checks for all service dependencies.
package health

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	stor "github.com/yourorg/storage-media-service/internal/storage"
	"github.com/yourorg/storage-media-service/pkg/logger"
)

// Status represents the health of a single dependency.
type Status string

const (
	StatusOK       Status = "ok"
	StatusDegraded Status = "degraded"
	StatusDown     Status = "down"
)

// CheckResult holds the result of a single health check.
type CheckResult struct {
	Name     string            `json:"name"`
	Status   Status            `json:"status"`
	Latency  time.Duration     `json:"latency_ms"`
	Error    string            `json:"error,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// Report is the aggregated health response.
type Report struct {
	Status    Status                 `json:"status"`
	Timestamp time.Time              `json:"timestamp"`
	Checks    map[string]CheckResult `json:"checks"`
	Version   string                 `json:"version,omitempty"`
}

// Checker is a named health check function.
type Checker struct {
	Name string
	Fn   func(ctx context.Context) CheckResult
}

// Registry holds all registered health checkers.
type Registry struct {
	mu       sync.RWMutex
	checkers []Checker
	version  string
	log      *logger.Logger
}

func NewRegistry(version string, log *logger.Logger) *Registry {
	return &Registry{version: version, log: log}
}

// Register adds a health checker.
func (r *Registry) Register(c Checker) {
	r.mu.Lock()
	r.checkers = append(r.checkers, c)
	r.mu.Unlock()
}

// RegisterStorage adds a storage adapter health check.
func (r *Registry) RegisterStorage(adapter stor.Adapter) {
	name := "storage:" + string(adapter.Provider())
	r.Register(Checker{
		Name: name,
		Fn: func(ctx context.Context) CheckResult {
			start := time.Now()
			err := adapter.Ping(ctx)
			latency := time.Since(start)

			if err != nil {
				return CheckResult{
					Name:    name,
					Status:  StatusDown,
					Latency: latency,
					Error:   err.Error(),
				}
			}
			return CheckResult{
				Name:    name,
				Status:  StatusOK,
				Latency: latency,
				Metadata: map[string]string{
					"provider": string(adapter.Provider()),
				},
			}
		},
	})
}

// RegisterRedis adds a Redis health check via ping.
func (r *Registry) RegisterRedis(pingFn func(ctx context.Context) error) {
	r.Register(Checker{
		Name: "redis",
		Fn: func(ctx context.Context) CheckResult {
			start := time.Now()
			err := pingFn(ctx)
			latency := time.Since(start)
			if err != nil {
				return CheckResult{Name: "redis", Status: StatusDown, Latency: latency, Error: err.Error()}
			}
			return CheckResult{Name: "redis", Status: StatusOK, Latency: latency}
		},
	})
}

// Run executes all registered checks concurrently.
func (r *Registry) Run(ctx context.Context) Report {
	r.mu.RLock()
	checkers := make([]Checker, len(r.checkers))
	copy(checkers, r.checkers)
	r.mu.RUnlock()

	type indexed struct {
		name   string
		result CheckResult
	}

	resultCh := make(chan indexed, len(checkers))
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	for _, c := range checkers {
		c := c
		go func() {
			result := c.Fn(checkCtx)
			resultCh <- indexed{name: c.Name, result: result}
		}()
	}

	report := Report{
		Status:    StatusOK,
		Timestamp: time.Now(),
		Checks:    make(map[string]CheckResult),
		Version:   r.version,
	}

	for range checkers {
		item := <-resultCh
		report.Checks[item.name] = item.result
		if item.result.Status == StatusDown {
			report.Status = StatusDown
		} else if item.result.Status == StatusDegraded && report.Status != StatusDown {
			report.Status = StatusDegraded
		}
	}

	return report
}

// ── HTTP Handlers ─────────────────────────────────────────────────────────────

// LivenessHandler always returns 200 — the process is alive.
func LivenessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"alive"}`))
	}
}

// ReadinessHandler runs all checks and returns 200 only if all are OK/degraded.
func (r *Registry) ReadinessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r2 *http.Request) {
		report := r.Run(r2.Context())

		status := http.StatusOK
		if report.Status == StatusDown {
			status = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(report)
	}
}

// DeepCheckHandler runs all checks (for internal use / monitoring).
func (r *Registry) DeepCheckHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r2 *http.Request) {
		report := r.Run(r2.Context())
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(report)
	}
}
