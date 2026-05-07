# Observability Service Refactor Pattern

Pattern aligned with user-coupon-service:

```text
cmd/*/main.go -> internal/app.Run()
internal/app  -> wiring/bootstrap
internal/adapter/inbound  -> input adapters
internal/adapter/outbound -> output adapters
internal/integration      -> infra/client/server
pkg/*                    -> service-local adapters for shared engine packages
```

Shared middleware is imported from `github.com/PlatformCore/libpackage/middleware/*` through `pkg/middleware` and existing middleware wiring.
Shared engine packages are adapted through `pkg/metrics`, `pkg/health`, `pkg/retry`, `pkg/logger`, `pkg/apperror`, and `observabilityguard`.

Legacy runtime logic was kept, but its startup wiring was extracted from main.go into `internal/app/app.go`.
