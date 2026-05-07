# pkg

Service-specific adapters around shared engine-core packages.

Put engine/direct shared package usage here, for example:
- metrics -> github.com/PlatformCore/libpackage/observability/metrics
- health -> github.com/PlatformCore/libpackage/observability/healthcheck
- retry -> github.com/PlatformCore/libpackage/resilience/retry
- app errors -> github.com/PlatformCore/libpackage/core/errors if needed

Do not put middleware wrapper imports here. Middleware belongs under internal/adapter/inbound/http/middleware.
