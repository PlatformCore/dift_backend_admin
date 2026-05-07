# Analytics & Reporting Service — Architecture

```
┌─────────────────────────────────────────────────────────────────────┐
│                     UPSTREAM SERVICES (13 sources)                  │
│  payment · billing · order · routing · user · user_driver ·         │
│  order_history · trip_history · coupon · promotion ·                │
│  user_coupon · user_reward · reward                                  │
└──────────────────────────┬──────────────────────────────────────────┘
                           │  JSON events (Kafka / RabbitMQ / HTTP)
                           ▼
┌─────────────────────────────────────────────────────────────────────┐
│                     INGESTION PIPELINE                               │
│  pipeline.go                                                         │
│  ┌──────────┐   ┌────────────┐   ┌──────────────────────────────┐  │
│  │  Ingest  │──▶│   Parser   │──▶│  Channel (buffer: 10,000)    │  │
│  │ (thread- │   │ (typed     │   │  → 16 worker goroutines      │  │
│  │  safe)   │   │  payload)  │   └──────────────────────────────┘  │
│  └──────────┘   └────────────┘                                      │
└──────────────────────────┬──────────────────────────────────────────┘
                           │  *ParsedEvent
                           ▼
┌─────────────────────────────────────────────────────────────────────┐
│                     ANALYTICS ENGINE (fan-out)                       │
│  engine.go — dispatches concurrently to all 6 analyzers             │
│                                                                      │
│  ┌────────────────┐  ┌──────────────────┐  ┌───────────────────┐   │
│  │ TripAnalyzer   │  │FinancialAnalyzer │  │  CouponAnalyzer   │   │
│  │ · heatmap      │  │ · revenue trend  │  │  · usage rate     │   │
│  │ · top routes   │  │ · commission     │  │  · expire rate    │   │
│  │ · cancel rate  │  │ · debt/settle    │  │  · reward points  │   │
│  └────────────────┘  └──────────────────┘  └───────────────────┘   │
│  ┌────────────────┐  ┌──────────────────┐  ┌───────────────────┐   │
│  │DriverAnalyzer  │  │RoutingAnalyzer   │  │  UserAnalyzer     │   │
│  │ · per-driver   │  │ · match rate     │  │  · registration   │   │
│  │ · zone dist.   │  │ · zone perf.     │  │  · tier dist.     │   │
│  │ · fleet rating │  │ · no-driver flag │  │  · retention      │   │
│  └────────────────┘  └──────────────────┘  └───────────────────┘   │
└──────────────────────────┬──────────────────────────────────────────┘
                           │
                           ▼
┌─────────────────────────────────────────────────────────────────────┐
│                     REPORT BUILDER                                   │
│  engine.go:ReportBuilder                                            │
│  Produces 12 typed ReportCards with Summary + Charts + Tables       │
└──────────────────────────┬──────────────────────────────────────────┘
                           │
                           ▼
┌─────────────────────────────────────────────────────────────────────┐
│                     HTTP API  (server.go)                            │
│                                                                      │
│  POST /events/ingest              — receive raw event bytes          │
│  GET  /reports                    — all 12 cards                     │
│  GET  /reports/{category}         — filter: trip|finance|coupon|...  │
│  GET  /analytics/trip/overview                                       │
│  GET  /analytics/trip/heatmap     — 24-hour demand array             │
│  GET  /analytics/trip/routes      — top origin→dest pairs            │
│  GET  /analytics/finance/overview                                    │
│  GET  /analytics/finance/payments — methods + failure reasons        │
│  GET  /analytics/coupon/usage                                        │
│  GET  /analytics/reward/points                                       │
│  GET  /analytics/driver/performance                                  │
│  GET  /analytics/routing/efficiency                                  │
│  GET  /analytics/user/behavior                                       │
│  GET  /health                                                        │
│  GET  /metrics/ingestion          — pipeline counters                │
└─────────────────────────────────────────────────────────────────────┘
```

## File Structure

```
analytics/
├── main.go                    ← entry point, wires everything
├── go.mod
├── domain/
│   └── events.go              ← ALL event types + payload structs
├── ingestion/
│   └── pipeline.go            ← parse → validate → channel → dispatch
├── analytics/
│   ├── analyzers.go           ← 6 independent analyzers (logic core)
│   └── engine.go              ← fan-out engine + 12 report card builders
└── server/
    └── server.go              ← HTTP REST API
```

## How to Extend

### Add a new event source
1. Add `EventSource` const in `domain/events.go`
2. Add payload struct in `domain/events.go`
3. Add `case` in `ingestion/pipeline.go:parse()`
4. Handle in the relevant analyzer's `Handle()` method

### Add a new report card
1. Add method `(rb *ReportBuilder) myNewCard(now time.Time) ReportCard`
2. Append call to `BuildAll()` in `engine.go`

### Connect to Kafka
```go
// adapter/kafka.go (you write this)
consumer.Consume(func(msg kafka.Message) {
    pipeline.Ingest(ctx, msg.Value)
})
```

### Connect to RabbitMQ / GCP Pub/Sub / AWS SQS
Same pattern — `pipeline.Ingest(ctx, rawBytes)` is the single entry point.

## Report Card Categories
| Category  | Cards |
|-----------|-------|
| `trip`    | overview · heatmap · routes · service-type |
| `finance` | overview · payment-methods · driver-debt |
| `coupon`  | coupon-usage · reward-points |
| `driver`  | driver-performance |
| `routing` | routing-efficiency |
| `user`    | user-behavior |

## Alert Thresholds (built-in)
| Condition | Level |
|-----------|-------|
| Cancel rate > 20% | warning |
| Completion rate < 70% | critical |
| Driver match rate < 80% | warning |
| Total driver debt > 100,000 | critical |
| Failed payments > 100 | warning |
