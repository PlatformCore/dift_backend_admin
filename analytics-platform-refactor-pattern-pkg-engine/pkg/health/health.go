package health

import (
	"context"
	"net/http"

	"github.com/PlatformCore/libpackage/observability/healthcheck"
)

type Registry struct{ core *healthcheck.Registry }

func New(service string) *Registry {
	reg := healthcheck.NewRegistry()
	reg.AddLiveness(service, healthcheck.FuncChecker(func(context.Context) error { return nil }))
	reg.AddReadiness("analytics-engine", healthcheck.FuncChecker(func(context.Context) error { return nil }))
	return &Registry{core: reg}
}
func (r *Registry) LivenessHandler() http.Handler  { return healthcheck.LivenessHandler(r.core) }
func (r *Registry) ReadinessHandler() http.Handler { return healthcheck.ReadinessHandler(r.core) }
