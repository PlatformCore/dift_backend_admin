# Service Integration Summary: `ride-admin-service-complete`

## Primary Responsibilities

- Admin control plane for coupon, promotion, member moderation, pricing config, reports, and notifications.
- Central orchestration service for operational actions from admin UI/API.

## Inbound Interfaces

- HTTP Admin API (`internal/interface/http/handler/*`)
  - coupon management
  - promotion management
  - member/admin operations
  - pricing config/zone operations
  - reporting
  - notification dispatch

## Outbound Integrations

### 1) `dift_backend_insentive/coupon-service`
- Adapter: `internal/adapter/outbound/grpc/coupon_service_adapter.go`
- Used by: `internal/application/coupon/service.go`
- Purpose:
  - sync coupon create/update/delete
  - targeted coupon grant to selected users

### 2) `dift_backend_insentive/promotion-service`
- Adapter: `internal/adapter/outbound/grpc/promotion_service_adapter.go`
- Used by: `internal/application/promotion/service.go`
- Purpose:
  - sync promotion lifecycle (create/update/delete)

### 3) `dift_backend_ridehailing/pricing-signals-service`
- Adapter: `internal/adapter/outbound/grpc/pricing_signals_service_adapter.go`
- Used by: `internal/application/pricing/service.go`
- Purpose:
  - invalidate/reload pricing signal config after admin pricing updates

### 4) `dift_backend_ridehailing/notification-service`
- Adapter: `internal/adapter/outbound/grpc/notification_service_adapter.go`
- Used by: `internal/interface/http/handler/notification_handler.go`
- Purpose:
  - immediate notification dispatch request
  - still publishes event for async fan-out/audit path

### 5) Event Broker (Kafka + NATS)
- Adapters:
  - `internal/infrastructure/broker/publisher.go`
  - `internal/infrastructure/broker/nats_proto_publisher.go`
  - `internal/infrastructure/broker/composite_publisher.go`
- Purpose:
  - domain events, audit trail, and cross-service async propagation

## Notes

- Runtime wiring is in `cmd/server/main.go`.
- gRPC connection lifecycle/health is handled by `internal/infrastructure/grpc/client_pool.go`.
