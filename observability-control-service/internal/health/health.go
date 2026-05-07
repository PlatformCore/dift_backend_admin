// Package health provides dependency health checks for liveness and readiness probes.
// Each checker runs independently; results are aggregated and exposed via HTTP.
package health

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// Status represents the health state of a dependency.
type Status string

const (
	StatusOK       Status = "ok"
	StatusDegraded Status = "degraded"
	StatusDown     Status = "down"
)

// CheckResult holds the result of a single health check.
type CheckResult struct {
	Name      string        `json:"name"`
	Status    Status        `json:"status"`
	Message   string        `json:"message,omitempty"`
	Latency   time.Duration `json:"latency_ms"`
	CheckedAt time.Time     `json:"checked_at"`
}

// Report is the aggregated health report.
type Report struct {
	Status    Status                 `json:"status"`
	Version   string                 `json:"version"`
	Uptime    string                 `json:"uptime"`
	Checks    map[string]CheckResult `json:"checks"`
	Timestamp time.Time              `json:"timestamp"`
}

// Checker is a named health check function.
type Checker interface {
	Name() string
	Check(ctx context.Context) CheckResult
}

// Registry holds all registered checkers.
type Registry struct {
	checkers  []Checker
	startTime time.Time
	version   string
	log       *zap.Logger
	mu        sync.RWMutex
	cache     *Report
	cacheTTL  time.Duration
	cachedAt  time.Time
}

// NewRegistry creates a new health registry.
func NewRegistry(version string, log *zap.Logger) *Registry {
	return &Registry{
		startTime: time.Now(),
		version:   version,
		log:       log,
		cacheTTL:  5 * time.Second,
	}
}

// Register adds a checker.
func (r *Registry) Register(c Checker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkers = append(r.checkers, c)
}

// Check runs all checkers concurrently and returns the aggregated report.
func (r *Registry) Check(ctx context.Context) *Report {
	r.mu.RLock()
	if r.cache != nil && time.Since(r.cachedAt) < r.cacheTTL {
		cached := r.cache
		r.mu.RUnlock()
		return cached
	}
	checkers := r.checkers
	r.mu.RUnlock()

	results := make(chan CheckResult, len(checkers))
	var wg sync.WaitGroup

	for _, c := range checkers {
		wg.Add(1)
		go func(ch Checker) {
			defer wg.Done()
			checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			results <- ch.Check(checkCtx)
		}(c)
	}

	wg.Wait()
	close(results)

	checks := make(map[string]CheckResult)
	overall := StatusOK

	for res := range results {
		checks[res.Name] = res
		if res.Status == StatusDown {
			overall = StatusDown
		} else if res.Status == StatusDegraded && overall != StatusDown {
			overall = StatusDegraded
		}
	}

	report := &Report{
		Status:    overall,
		Version:   r.version,
		Uptime:    time.Since(r.startTime).Round(time.Second).String(),
		Checks:    checks,
		Timestamp: time.Now().UTC(),
	}

	r.mu.Lock()
	r.cache = report
	r.cachedAt = time.Now()
	r.mu.Unlock()

	return report
}

// LivenessHandler returns 200 if the service is alive (not deadlocked/panicked).
func (r *Registry) LivenessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{
			"status": "alive",
			"uptime": time.Since(r.startTime).Round(time.Second).String(),
		})
	}
}

// ReadinessHandler returns 200 only when all critical deps are healthy.
func (r *Registry) ReadinessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		report := r.Check(req.Context())
		w.Header().Set("Content-Type", "application/json")
		if report.Status == StatusDown {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		json.NewEncoder(w).Encode(report)
	}
}

// FullHandler returns detailed report for /healthz/full (internal use).
func (r *Registry) FullHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		report := r.Check(req.Context())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(report)
	}
}

// ── Built-in Checkers ────────────────────────────────────────────────────────

// PostgresChecker pings the Postgres database.
type PostgresChecker struct {
	db *sql.DB
}

func NewPostgresChecker(db *sql.DB) *PostgresChecker {
	return &PostgresChecker{db: db}
}

func (c *PostgresChecker) Name() string { return "postgres" }

func (c *PostgresChecker) Check(ctx context.Context) CheckResult {
	start := time.Now()
	if err := c.db.PingContext(ctx); err != nil {
		return CheckResult{
			Name: c.Name(), Status: StatusDown,
			Message: err.Error(), Latency: time.Since(start), CheckedAt: time.Now(),
		}
	}
	var version string
	_ = c.db.QueryRowContext(ctx, "SELECT version()").Scan(&version)
	return CheckResult{
		Name: c.Name(), Status: StatusOK,
		Message: version, Latency: time.Since(start), CheckedAt: time.Now(),
	}
}

// RedisChecker pings Redis.
type RedisChecker struct {
	client *redis.Client
}

func NewRedisChecker(client *redis.Client) *RedisChecker {
	return &RedisChecker{client: client}
}

func (c *RedisChecker) Name() string { return "redis" }

func (c *RedisChecker) Check(ctx context.Context) CheckResult {
	start := time.Now()
	if err := c.client.Ping(ctx).Err(); err != nil {
		return CheckResult{
			Name: c.Name(), Status: StatusDown,
			Message: err.Error(), Latency: time.Since(start), CheckedAt: time.Now(),
		}
	}
	info := c.client.Info(ctx, "server").Val()
	msg := "pong"
	if info != "" {
		msg = "connected"
	}
	return CheckResult{
		Name: c.Name(), Status: StatusOK,
		Message: msg, Latency: time.Since(start), CheckedAt: time.Now(),
	}
}

// HTTPChecker checks an external HTTP endpoint.
type HTTPChecker struct {
	name   string
	url    string
	warnMs int64
	client *http.Client
}

func NewHTTPChecker(name, url string, warnMs int64) *HTTPChecker {
	return &HTTPChecker{
		name: name, url: url, warnMs: warnMs,
		client: &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *HTTPChecker) Name() string { return c.name }

func (c *HTTPChecker) Check(ctx context.Context) CheckResult {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return CheckResult{Name: c.Name(), Status: StatusDown, Message: err.Error(), CheckedAt: time.Now()}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return CheckResult{Name: c.Name(), Status: StatusDown, Message: err.Error(), Latency: time.Since(start), CheckedAt: time.Now()}
	}
	resp.Body.Close()
	latency := time.Since(start)

	status := StatusOK
	if latency.Milliseconds() > c.warnMs {
		status = StatusDegraded
	}
	if resp.StatusCode >= 500 {
		status = StatusDown
	}
	return CheckResult{
		Name: c.Name(), Status: status,
		Message: fmt.Sprintf("HTTP %d", resp.StatusCode),
		Latency: latency, CheckedAt: time.Now(),
	}
}

// KafkaChecker checks Kafka broker connectivity.
type KafkaChecker struct {
	brokers []string
}

func NewKafkaChecker(brokers []string) *KafkaChecker {
	return &KafkaChecker{brokers: brokers}
}

func (c *KafkaChecker) Name() string { return "kafka" }

func (c *KafkaChecker) Check(ctx context.Context) CheckResult {
	start := time.Now()
	if len(c.brokers) == 0 {
		return CheckResult{Name: c.Name(), Status: StatusDown, Message: "no brokers configured", CheckedAt: time.Now()}
	}
	// TCP dial each broker
	for _, broker := range c.brokers {
		conn, err := (&http.Transport{}).DialContext(ctx, "tcp", broker)
		if err != nil {
			return CheckResult{
				Name: c.Name(), Status: StatusDown,
				Message: fmt.Sprintf("broker %s unreachable: %v", broker, err),
				Latency: time.Since(start), CheckedAt: time.Now(),
			}
		}
		conn.Close()
	}
	return CheckResult{
		Name: c.Name(), Status: StatusOK,
		Message: fmt.Sprintf("%d brokers reachable", len(c.brokers)),
		Latency: time.Since(start), CheckedAt: time.Now(),
	}
}
