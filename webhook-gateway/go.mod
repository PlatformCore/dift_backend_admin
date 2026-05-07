module webhook-gateway

go 1.22

require (
	github.com/go-chi/chi/v5 v5.1.0
	github.com/google/uuid v1.6.0
	github.com/nats-io/nats.go v1.36.0
	github.com/prometheus/client_golang v1.20.0
	github.com/redis/go-redis/v9 v9.6.1
	go.opentelemetry.io/otel v1.30.0
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc v1.30.0
	go.opentelemetry.io/otel/sdk v1.30.0
	go.opentelemetry.io/otel/semconv/v1.26.0 v1.26.0
	go.opentelemetry.io/otel/trace v1.30.0
	golang.org/x/time v0.6.0
	google.golang.org/grpc v1.67.0
)

// Shared enterprise packages used by service-local pkg adapters.
require (
	github.com/PlatformCore/libpackage/middleware v0.0.0
	github.com/PlatformCore/libpackage/observability v0.0.0
	github.com/PlatformCore/libpackage/resilience v0.0.0
	github.com/PlatformCore/libpackage/core v0.0.0
	github.com/PlatformCore/libpackage/messaging v0.0.0
)
