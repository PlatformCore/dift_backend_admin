package health

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	_ "github.com/PlatformCore/libpackage/observability/healthcheck"
)

type CheckFunc func(context.Context) error
type Checker struct {
	service string
	mu      sync.RWMutex
	deps    map[string]CheckFunc
}

func New(service string) *Checker {
	if service == "" {
		service = "observability-service"
	}
	return &Checker{service: service, deps: map[string]CheckFunc{}}
}

var Default = New("observability-service")

func Register(name string, fn CheckFunc)              { Default.Register(name, fn) }
func (c *Checker) Register(name string, fn CheckFunc) { c.mu.Lock(); c.deps[name] = fn; c.mu.Unlock() }
func LivenessHandler() http.HandlerFunc               { return Default.LivenessHandler() }
func ReadinessHandler() http.HandlerFunc              { return Default.ReadinessHandler() }
func (c *Checker) LivenessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"service": c.service, "status": "ok", "time": time.Now().UTC()})
	}
}
func (c *Checker) ReadinessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c.mu.RLock()
		deps := make(map[string]CheckFunc, len(c.deps))
		for k, v := range c.deps {
			deps[k] = v
		}
		c.mu.RUnlock()
		results := map[string]string{}
		status := "ready"
		for name, fn := range deps {
			if err := fn(r.Context()); err != nil {
				results[name] = err.Error()
				status = "not_ready"
			} else {
				results[name] = "ok"
			}
		}
		if status != "ready" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"service": c.service, "status": status, "dependencies": results})
	}
}
func AlwaysUp(context.Context) error { return nil }
