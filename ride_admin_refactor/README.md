db ide Admin Service — Enterprise ERP-style Admin Gateway

## Architecture Overview

```
ride-admin-service/
├── cmd/
│   └── server/
│       └── main.go                    # Entry point
├── internal/
│   ├── domain/                        # Pure domain — no frameworks
│   │   ├── admin/
│   │   │   ├── entity.go              # Admin user, role, permission entities
│   │   │   └── policy.go             # RBAC policy engine
│   │   ├── coupon/
│   │   │   ├── entity.go              # Coupon aggregate
│   │   │   ├── rule.go               # Eligibility rule engine
│   │   │   └── campaign.go           # Campaign aggregate
│   │   ├── promotion/
│   │   │   ├── entity.go              # Promotion aggregate
│   │   │   ├── banner.go             # Banner/media entity
│   │   │   └── targeting.go          # Audience targeting engine
│   │   ├── member/
│   │   │   ├── entity.go              # User & Driver entities
│   │   │   └── lifecycle.go          # Member lifecycle state machine
│   │   ├── partner/
│   │   │   ├── entity.go              # Partner/store aggregate
│   │   │   └── catalog.go            # Product/service catalog
│   │   ├── pricing/
│   │   │   ├── entity.go              # PricingConfig aggregate
│   │   │   ├── variables.go          # All pricing variables
│   │   │   ├── zone.go               # Geofence zone entity
│   │   │   └── calculator.go         # Price variable composer
│   │   ├── notification/
│   │   │   └── entity.go              # Notification templates
│   │   ├── report/
│   │   │   ├── entity.go              # Report definition entity
│   │   │   └── builder.go            # Report query builder
│   │   └── support/
│   │       └── entity.go              # Support ticket entity
│   ├── application/                   # Use cases / orchestration
│   │   ├── coupon/
│   │   │   └── service.go
│   │   ├── promotion/
│   │   │   └── service.go
│   │   ├── member/
│   │   │   └── service.go
│   │   ├── partner/
│   │   │   └── service.go
│   │   ├── pricing/
│   │   │   └── service.go
│   │   ├── report/
│   │   │   └── service.go
│   │   └── notification/
│   │       └── service.go
│   ├── infrastructure/                # Adapters to external world
│   │   ├── broker/
│   │   │   ├── publisher.go          # Message broker publisher (Kafka/RabbitMQ)
│   │   │   └── consumer.go           # Event consumer
│   │   ├── grpc/
│   │   │   ├── client_pool.go        # gRPC connection pool
│   │   │   └── clients/
│   │   │       ├── coupon_client.go
│   │   │       ├── promotion_client.go
│   │   │       ├── pricing_client.go
│   │   │       └── member_client.go
│   │   ├── http/
│   │   │   └── clients/
│   │   │       ├── partner_client.go
│   │   │       └── notification_client.go
│   │   ├── cache/
│   │   │   └── redis.go              # Redis cache layer
│   │   ├── storage/
│   │   │   └── s3.go                 # S3/MinIO media storage
│   │   ├── repository/
│   │   │   ├── admin_repo.go
│   │   │   ├── audit_repo.go
│   │   │   └── report_repo.go
│   │   └── persistence/
│   │       └── postgres.go
│   └── interface/                    # Delivery layer
│       ├── http/
│       │   ├── server.go
│       │   ├── middleware/
│       │   │   ├── auth.go
│       │   │   ├── rbac.go
│       │   │   ├── ratelimit.go
│       │   │   └── audit.go
│       │   └── handler/
│       │       ├── coupon_handler.go
│       │       ├── promotion_handler.go
│       │       ├── member_handler.go
│       │       ├── partner_handler.go
│       │       ├── pricing_handler.go
│       │       ├── report_handler.go
│       │       └── notification_handler.go
│       └── grpc/
│           └── server.go             # gRPC server (for other services to call admin)
├── pkg/
│   ├── errors/
│   │   └── errors.go                 # Domain error types
│   ├── events/
│   │   └── events.go                 # All event definitions
│   ├── geo/
│   │   └── geo.go                    # Geofence utilities (polygon, point-in-polygon)
│   └── pagination/
│       └── pagination.go
├── proto/                            # Protobuf definitions
│   └── admin/
│       └── v1/
│           └── admin.proto
├── migrations/                       # DB migrations
├── docker-compose.yml
├── Dockerfile
└── go.mod
```

## Communication Strategy

| Interaction | Protocol | Reason |
|---|---|---|
| Admin → Coupon Service | gRPC | Low latency, typed, bidirectional |
| Admin → Promotion Service | gRPC | Schema enforcement |
| Admin → Pricing Service | gRPC + Cache | Read-heavy, cache-first |
| Admin → Member Service | gRPC | CRUD operations |
| Admin → Notification Service | Message Broker (Kafka) | Fire-and-forget, fan-out |
| Admin → Partner Service | HTTP REST | External-compatible |
| Admin → S3/Media | AWS SDK | Direct, no service needed |
| Events (broadcast) | Kafka | Async, resilient |

## Files to Add (not in this repo)
- `proto/` compiled `.pb.go` files (run `buf generate`)  
- `migrations/*.sql` files (use golang-migrate)
- `configs/config.yaml` (Viper config)
- `deployments/k8s/*.yaml` (Kubernetes manifests)
- Integration tests under `tests/`
