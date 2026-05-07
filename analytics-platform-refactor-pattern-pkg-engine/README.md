# Analytics Platform Refactor Pattern + PKG Engine

Unified analytics platform refactored to the same microservice pattern used by the user-coupon-service refactor.

## Structure

```text
cmd/server/main.go                 # thin entrypoint
internal/app/                      # bootstrap + wiring
internal/adapter/inbound/http      # public/admin HTTP adapters
internal/adapter/inbound/event     # event adapter placeholder
internal/adapter/outbound          # outbound adapters, ready for webhooks/storage
internal/integration               # infra/client/server only
internal/analytics                 # analytics engines/analyzers/report builders
internal/ingestion                 # ingestion pipeline
internal/domain                    # event contracts/domain payloads
pkg/                               # direct engine-core usage, not middleware wrapper
ui/                                # dashboard UI
```

## Pattern

- Middleware is imported directly from `github.com/PlatformCore/libpackage/...` in wiring.
- Engine-core direct usage is wrapped in `pkg/metrics`, `pkg/health`, `pkg/retry`, `pkg/apperror`, and `pkg/analyticsguard`.
- `main.go` only starts/shuts down the app.
- `integration` stays separate as infrastructure.

## Run

```bash
go run ./cmd/server
```
