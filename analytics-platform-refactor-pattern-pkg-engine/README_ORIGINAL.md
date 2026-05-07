# Analytics & Reporting Platform — Enterprise Edition

## Architecture

```
┌────────────────────────────────────────────────────────────┐
│  13 Business Services + 8 Observability Sources            │
│  (payment · order · routing · user · driver · coupon ·     │
│   reward · billing · log · metric · trace · error · APM    │
│   · infra · alert · admin)                                  │
└──────────────────────────┬─────────────────────────────────┘
                           │ JSON events (HTTP / Kafka / MQ)
                           ▼
┌──────────────────────────────────────────────────────────┐
│  Ingestion Pipeline  (16 workers, 10k buffer)            │
│  pipeline.go → parse → validate → typed structs          │
└──────────────────────────┬───────────────────────────────┘
                           │
                           ▼
┌──────────────────────────────────────────────────────────┐
│  EngineObservability  — 18 Analyzers (concurrent fan-out) │
│                                                           │
│  BASE (6)         ADVANCED (5)      ELITE (6)            │
│  ─────────        ──────────        ──────                │
│  Trip             Surge             Forecast (HW)         │
│  Finance          Anomaly (EWM)     Fraud (7-signal)      │
│  Coupon           Cohort            Leakage (6-cat)       │
│  Driver           GeoCluster        Churn (hazard)        │
│  Routing          SLA (P99)         KPIStream (ring-buf)  │
│  User                               Correlation (Pearson) │
│                                                           │
│  OBSERVABILITY (1)                                        │
│  ─────────────────                                        │
│  ObservabilityAnalyzer                                    │
│  Logs · Metrics · Traces · Errors · APM · Infra · Alerts  │
└──────────────────────────┬───────────────────────────────┘
                           │
              ┌────────────┴────────────┐
              ▼                         ▼
  Public API :8080          Admin API :8081
  POST /events/ingest       GET /admin/reports
  GET  /health              GET /admin/analytics/*
                            GET /admin/observability/*
                            GET /admin/ws  (SSE)
                            PUT /admin/config
                            GET /admin/reports/export/csv
```

## Files

```
analytics/
├── main.go                              ← entry, wires 2 HTTP servers
├── go.mod
├── Dockerfile
├── docker-compose.yml
│
├── domain/
│   ├── events.go                        ← 13 service contracts
│   └── observability.go                 ← log/metric/trace/error/APM/infra/admin
│
├── ingestion/
│   └── pipeline.go                      ← parse → channel → 16 workers
│
├── analytics/
│   ├── analyzers.go                     ← Trip · Finance · Coupon · Driver · Routing · User
│   ├── analyzers_advanced.go            ← Surge · Anomaly · Cohort · GeoCluster · SLA
│   ├── analyzers_elite.go               ← Forecast · Fraud · Leakage · Churn
│   ├── analyzers_elite2.go              ← KPIStream · Correlation
│   ├── observability_analyzer.go        ← ObservabilityAnalyzer (logs/traces/errors/infra)
│   ├── engine.go                        ← base Engine + 12 report cards
│   ├── engine_advanced.go               ← +5 analyzers + 6 report cards
│   ├── engine_elite.go                  ← +6 analyzers + 6 report cards
│   └── engine_observability.go          ← +1 analyzer + 8 report cards + PerformanceAudit
│
├── admin/
│   └── admin_integration.go             ← AdminServer · WebSocket · Config · Export
│
├── server/
│   └── server.go                        ← public API server
│
└── ui/                                  ← React + TypeScript dashboard
    ├── src/
    │   ├── App.tsx                      ← full dashboard (8 tabs, all charts)
    │   ├── main.tsx
    │   └── index.css
    ├── package.json
    ├── vite.config.ts
    ├── tailwind.config.js
    ├── Dockerfile.ui
    └── nginx.conf
```

## Quick Start

### Option 1 — Docker Compose (recommended)
```bash
cp ui/.env.example ui/.env
docker-compose up --build
# Dashboard: http://localhost:3000
# Admin API: http://localhost:8081
```

### Option 2 — Local dev
```bash
# Terminal 1: Go backend
go run .

# Terminal 2: React dashboard
cd ui
cp .env.example .env
npm install
npm run dev
# Dashboard: http://localhost:3000
```

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | Public ingest API address |
| `ADMIN_ADDR` | `:8081` | Admin API address |
| `ADMIN_API_KEY` | `dev-secret-key` | Auth key for admin endpoints |

## Key Admin API Endpoints

| Method | Path | Description |
|---|---|---|
| `GET` | `/admin/reports` | All 32 report cards |
| `GET` | `/admin/analytics/executive` | Executive summary |
| `GET` | `/admin/analytics/performance-audit` | SWOR audit (cross-system) |
| `GET` | `/admin/analytics/kpi?window=5m` | Live KPI sliding window |
| `GET` | `/admin/analytics/fraud` | Fraud cases + signal breakdown |
| `GET` | `/admin/analytics/forecast` | 24h demand forecast |
| `GET` | `/admin/analytics/churn` | Driver + user churn scores |
| `GET` | `/admin/analytics/risk-matrix` | 5-dimension risk matrix |
| `GET` | `/admin/observability/errors` | Error fingerprints + velocity |
| `GET` | `/admin/observability/services` | Service health map |
| `GET` | `/admin/observability/dependencies` | Inferred call graph |
| `GET` | `/admin/observability/slow-queries` | Top slow DB queries |
| `GET` | `/admin/observability/alerts` | Active + MTTR history |
| `GET` | `/admin/ws` | SSE real-time push stream |
| `GET` | `/admin/reports/export/csv` | CSV export of all reports |
| `PUT` | `/admin/config` | Update runtime thresholds |
| `POST` | `/admin/events/ingest/batch` | Batch event ingestion |

## Sending Events

```bash
# Single event
curl -X POST http://localhost:8080/events/ingest \
  -H "Content-Type: application/json" \
  -d '{
    "event_id": "e1",
    "source": "order_service",
    "type": "order.completed",
    "occurred_at": "2024-01-15T14:30:00Z",
    "version": "1",
    "trace_id": "trace-abc",
    "payload": {
      "order_id": "ord-001",
      "user_id": "usr-42",
      "driver_id": "drv-7",
      "service_type": "car",
      "origin_lat": 13.7563,
      "origin_lng": 100.5018,
      "origin_label": "Siam BTS",
      "dest_lat": 13.7308,
      "dest_lng": 100.5234,
      "dest_label": "Silom",
      "estimated_fare": 120.0,
      "actual_fare": 115.0,
      "distance_km": 6.2,
      "duration_min": 22.0,
      "hour_of_day": 14,
      "day_of_week": "Monday"
    }
  }'

# Observability / log error
curl -X POST http://localhost:8080/events/ingest \
  -d '{
    "event_id": "e2",
    "source": "log_aggregator",
    "type": "log.error",
    "occurred_at": "2024-01-15T14:31:00Z",
    "version": "1",
    "trace_id": "trace-xyz",
    "payload": {
      "level": "error",
      "service": "payment_service",
      "message": "Payment gateway timeout",
      "stack_trace": "at processPayment (payment.go:142)"
    }
  }'
```

## Connecting Kafka

```go
// adapter/kafka_adapter.go (you write this)
consumer := kafka.NewReader(kafka.ReaderConfig{
    Brokers: []string{"kafka:9092"},
    GroupID: "analytics-consumer",
    Topic:   "platform-events",
})
for {
    msg, _ := consumer.ReadMessage(ctx)
    pipeline.Ingest(ctx, msg.Value) // single line
}
```

## Report Categories

| Category | Cards | Key Insight |
|---|---|---|
| `trip` | 4 | Heatmap, routes, service types, completion rate |
| `finance` | 4 | Revenue trend, commissions, debt, payment methods |
| `coupon` | 2 | Usage/expire rate, reward tier upgrades |
| `driver` | 1 | Per-driver profile, zone distribution |
| `routing` | 1 | Match rate per zone, avg match time |
| `user` | 1 | Retention, tier distribution |
| `surge` | 1 | Real-time multiplier by zone |
| `anomaly` | 1 | Z-score outliers with EWM baseline |
| `cohort` | 1 | Weekly retention matrix |
| `geo` | 1 | Pickup/dropoff density heatmap |
| `sla` | 1 | P50/P95/P99 latency per service |
| `forecast` | 1 | Holt-Winters 12h demand forecast + CI |
| `fraud` | 1 | 7-signal fraud scoring, top cases |
| `churn` | 1 | Driver + user churn hazard scores |
| `kpi` | 1 | Sliding window real-time KPIs |
| `correlation` | 1 | Pearson r matrix + causal chains |
| `observability` | 5 | Health map, errors, deps, infra, alerts |
| `audit` | 1 | Performance audit SWOR + score 0-100 |
| `executive` | 1 | Cross-system executive summary |
