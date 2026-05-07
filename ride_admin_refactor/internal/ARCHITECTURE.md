# Ride Admin Service Architecture

This service now follows the same layered style used by `pricing-signals-service`.

## Layers

- `cmd/server`: composition root and dependency wiring
- `internal/interface/http/handler`: inbound HTTP handlers (API boundary)
- `internal/application/*`: business use-cases and orchestration
- `internal/domain/*`: entities and business rules
- `internal/adapter/http`: runtime server adapter
- `internal/adapter/outbound/grpc`: outbound adapters per downstream service
- `internal/infrastructure/*`: infra implementations (broker/cache/repository/storage/grpc pool)

## Data Flow

1. Request enters via HTTP handler (`internal/interface/http/handler/*`).
2. Handler maps request DTO -> application command.
3. Application service executes domain logic and persistence.
4. Application calls outbound ports implemented by adapters:
   - coupon-service adapter
   - promotion-service adapter
   - pricing-signals-service adapter
   - notification-service adapter
5. Events are published via broker adapters (Kafka/NATS).

## Outbound Adapter Mapping

- `coupon_service_adapter.go`: sync coupon state and targeted grants
- `promotion_service_adapter.go`: sync promotion lifecycle
- `pricing_signals_service_adapter.go`: invalidate pricing signal cache/config
- `notification_service_adapter.go`: dispatch notification requests
