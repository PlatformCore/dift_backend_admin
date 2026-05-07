module github.com/observability-control

go 1.22

require (
	// ── Routing ──────────────────────────────────────────────────────────────
	github.com/go-chi/chi/v5 v5.1.0

	// ── Configuration ────────────────────────────────────────────────────────
	github.com/spf13/viper v1.19.0

	// ── Logging ───────────────────────────────────────────────────────────────
	go.uber.org/zap v1.27.0
	gopkg.in/natefinish/lumberjack.v2 v2.2.1

	// ── Metrics ───────────────────────────────────────────────────────────────
	github.com/prometheus/client_golang v1.20.0

	// ── OpenTelemetry ─────────────────────────────────────────────────────────
	go.opentelemetry.io/otel v1.28.0
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc v1.28.0
	go.opentelemetry.io/otel/sdk v1.28.0
	go.opentelemetry.io/otel/sdk/trace v1.28.0
	go.opentelemetry.io/otel/semconv/v1.21.0 v1.21.0
	go.opentelemetry.io/otel/trace v1.28.0
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.53.0

	// ── Rate limiting ─────────────────────────────────────────────────────────
	golang.org/x/time v0.6.0

	// ── gRPC ─────────────────────────────────────────────────────────────────
	google.golang.org/grpc v1.65.0

	// ── YAML ─────────────────────────────────────────────────────────────────
	gopkg.in/yaml.v3 v3.0.1

	// ── JWT ───────────────────────────────────────────────────────────────────
	github.com/golang-jwt/jwt/v5 v5.2.1

	// ── Kafka ─────────────────────────────────────────────────────────────────
	github.com/segmentio/kafka-go v0.4.47

	// ── Redis ─────────────────────────────────────────────────────────────────
	github.com/redis/go-redis/v9 v9.6.1

	// ── Database ─────────────────────────────────────────────────────────────
	github.com/jackc/pgx/v5 v5.6.0

	// ── Utilities ────────────────────────────────────────────────────────────
	github.com/google/uuid v1.6.0
)

// Shared enterprise packages used by service-local pkg adapters.
require (
	github.com/PlatformCore/libpackage/middleware v0.0.0
	github.com/PlatformCore/libpackage/observability v0.0.0
	github.com/PlatformCore/libpackage/resilience v0.0.0
	github.com/PlatformCore/libpackage/core v0.0.0
	github.com/PlatformCore/libpackage/messaging v0.0.0
)
