# Ride Admin Service Refactor Report

Pattern aligned with the latest user-coupon-service refactor.

## Changed

- `internal/infrastructure/*` -> `internal/integration/*` as infra/client layer.
- `internal/interface/http/*` -> `internal/adapter/inbound/http/*` as inbound HTTP adapter.
- `internal/adapter/http/*` -> `internal/adapter/inbound/runtime/*` as runtime server adapter.
- `cmd/server/main.go` is now thin and delegates to `internal/app.Run()`.
- Original main wiring moved to `internal/app/bootstrap.go`.
- `cmd/server/stubs.go` moved to `internal/app/stubs.go`.
- `internal/servicecore` removed from service internals:
  - health moved to `pkg/health`.
  - engine/middleware bundle moved to `pkg/enginebundle`.
- Added direct service packages in `pkg/` for non-middleware engine-side usage:
  - `pkg/metrics`
  - `pkg/health`
  - `pkg/logger`
  - `pkg/retry`
  - `pkg/apperror`
  - `pkg/adminguard`

## Kept

- Domain/application/service behavior kept intact.
- `pkg/errors` kept because it is actively imported by domain/application/repository code.
- Service-specific HTTP auth/RBAC/response helpers kept under inbound HTTP adapter because they are business/admin adapter logic, not unused wrappers.

## Dependency direction

- inbound adapter -> handler/application
- application/service -> domain + ports
- outbound adapter -> downstream infra clients
- integration -> low-level Redis/Kafka/NATS/gRPC/S3/Postgres clients
- app/bootstrap -> wires all concrete dependencies
