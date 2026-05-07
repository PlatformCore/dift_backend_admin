# 🔭 Observability Control Service (OCS)

> **Enterprise-Grade · Multi-Tenant · High Availability**  
> Unified control plane for Logs · Metrics · Traces · Alerts

---

## Architecture

```
┌─────────────────────────────────────────────────────────────────────┐
│                   Observability Control Service                      │
│                                                                      │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────────────────┐  │
│  │  HTTP :8080  │  │  gRPC :9090  │  │   /metrics (Prometheus)  │  │
│  └──────┬───────┘  └──────┬───────┘  └──────────────────────────┘  │
│         │                 │                                          │
│  ┌──────▼─────────────────▼──────────────────────────────────────┐  │
│  │                    Middleware Stack                            │  │
│  │  Auth · Tracing · Metrics · RateLimit · Tenant · CORS · Log   │  │
│  └──────────────────────────────┬─────────────────────────────── ┘  │
│                                 │                                    │
│  ┌──────────┐  ┌─────────────┐  │  ┌──────────────┐                │
│  │  Logger  │  │   Tracing   │  │  │   Metrics    │                │
│  │  (zap)   │  │ (OTEL/gRPC) │  │  │ (Prometheus) │                │
│  └──────────┘  └─────────────┘  │  └──────────────┘                │
│                                 │                                    │
│  ┌──────────────────────────────▼────────────────────────────────┐  │
│  │                   Collector Pipeline                           │  │
│  │                                                                │  │
│  │  Sources: Kafka · HTTP · Syslog                                │  │
│  │  Processors: Redaction · Enrichment · TailSampling             │  │
│  │  Exporters: Loki · Tempo · Prometheus RW · ES · S3            │  │
│  └────────────────────────────────────────────────────────────── ┘  │
│                                                                      │
│  ┌───────────────────────────────────────────────────────────────┐  │
│  │                     Alert Engine                               │  │
│  │                                                                │  │
│  │  Rules (YAML) → Evaluator → StateStore → Dedup → Group        │  │
│  │  Dispatcher: Slack · PagerDuty · OpsGenie · Email · Webhook   │  │
│  └───────────────────────────────────────────────────────────────┘  │
└─────────────────────────────────────────────────────────────────────┘

External Stack:
  Loki (logs)  ·  Tempo (traces)  ·  Prometheus (metrics)
  Grafana (visualization)  ·  Kafka (streaming)
  PostgreSQL (state)  ·  Redis (cache/dedup)
```

---

## Quick Start

```bash
# 1. Start the full stack
make docker-up

# 2. Check health
make health

# 3. Ingest a test log
make ingest-test-log

# 4. Fire a test alert
make fire-test-alert

# 5. Open Grafana
open http://localhost:3000   # admin / admin
```

---

## Project Layout

```
observability-control-service/
├── cmd/
│   └── main.go                     # Entry point + bootstrap
├── internal/
│   ├── config/
│   │   └── config.go               # Full config schema + Viper loader
│   ├── logger/
│   │   └── logger.go               # Zap + sampling + file rotation
│   ├── tracing/
│   │   └── tracing.go              # OTEL tracer init (OTLP/gRPC)
│   ├── metrics/
│   │   └── registry.go             # Prometheus registry (all instruments)
│   ├── collector/
│   │   ├── collector.go            # Pipeline manager
│   │   ├── scraper.go              # Prometheus-compatible scraper
│   │   ├── processors.go           # Redaction + Enrichment
│   │   ├── exporters.go            # Loki · Tempo · Elasticsearch
│   │   └── types.go                # Shared DTOs
│   ├── alert/
│   │   ├── engine.go               # Rule eval · StateStore · Dedup · Group
│   │   ├── channels.go             # Slack · PD · OpsGenie · Email · Webhook
│   │   └── rules.go                # YAML rule loader
│   ├── router/
│   │   ├── router.go               # Chi router + middleware wiring
│   │   └── handlers.go             # Log · Metric · Trace · Alert handlers
│   └── middleware/
│       └── middleware.go           # Auth · Tracing · Metrics · RateLimit…
├── config/
│   ├── config.yaml                 # Full production config (documented)
│   └── rules/
│       └── default.yaml            # Infrastructure + app alert rules
├── deploy/
│   ├── k8s.yaml                    # Deployment · HPA · PDB · Ingress
│   ├── db/init.sql                 # PostgreSQL schema
│   ├── otel-collector-config.yaml  # OTel Collector pipelines
│   ├── prometheus.yml              # Prometheus scrape config
│   ├── loki-config.yaml            # Loki storage config
│   ├── tempo-config.yaml           # Tempo trace storage
│   └── alertmanager.yml            # Alertmanager routing
├── docker-compose.yaml             # Full local stack (10 services)
├── Dockerfile                      # Multi-stage scratch image
├── Makefile                        # Dev workflow commands
└── go.mod                          # Dependencies
```

---

## Configuration

All config keys can be overridden via environment variables with prefix `OCS_`:

| Config Key | Env Var | Default |
|---|---|---|
| `server.addr` | `OCS_SERVER_ADDR` | `:8080` |
| `logger.level` | `OCS_LOGGER_LEVEL` | `info` |
| `tracing.enabled` | `OCS_TRACING_ENABLED` | `true` |
| `tracing.sampling_ratio` | `OCS_TRACING_SAMPLING_RATIO` | `0.1` |
| `auth.jwt.secret` | `OCS_AUTH_JWT_SECRET` | _(required)_ |
| `alert.channels.slack.webhook_url` | `OCS_ALERT_CHANNELS_SLACK_WEBHOOK_URL` | _(optional)_ |
| `storage.dsn` | `OCS_STORAGE_DSN` | _(required)_ |

---

## API Reference

### Logs
| Method | Path | Description |
|---|---|---|
| `POST` | `/api/v1/logs` | Ingest single log entry |
| `POST` | `/api/v1/logs/batch` | Ingest batch (max 10,000) |
| `GET`  | `/api/v1/logs/query` | Query logs (proxies Loki) |
| `GET`  | `/api/v1/logs/stream` | Live log tail (SSE) |

### Metrics
| Method | Path | Description |
|---|---|---|
| `GET`  | `/api/v1/metrics/query` | Instant query (proxies Prometheus) |
| `GET`  | `/api/v1/metrics/query_range` | Range query |
| `POST` | `/api/v1/metrics/scrape_targets` | Add scrape target |
| `GET`  | `/api/v1/metrics/scrape_targets` | List targets |

### Traces
| Method | Path | Description |
|---|---|---|
| `POST` | `/api/v1/traces` | Ingest spans |
| `GET`  | `/api/v1/traces/{trace_id}` | Get trace (proxies Tempo) |
| `GET`  | `/api/v1/traces/search` | Search traces |

### Alerts
| Method | Path | Description |
|---|---|---|
| `GET`  | `/api/v1/alerts` | List active alerts |
| `POST` | `/api/v1/alerts` | Fire manual alert |
| `GET`  | `/api/v1/alerts/rules` | List loaded rules |
| `POST` | `/api/v1/alerts/rules/reload` | Hot-reload rules from disk |
| `GET`  | `/api/v1/alerts/history` | Alert history |
| `POST` | `/api/v1/alerts/silence` | Create silence |
| `DELETE`| `/api/v1/alerts/silence/{id}` | Delete silence |

### System
| Method | Path | Description |
|---|---|---|
| `GET` | `/healthz` | Liveness probe |
| `GET` | `/readyz` | Readiness probe |
| `GET` | `/metrics` | Prometheus metrics |

---

## Alert Rules Format

```yaml
groups:
  - name: my-service
    rules:
      - name: HighErrorRate
        expr: |
          rate(http_requests_total{status_code=~"5.."}[5m])
          / rate(http_requests_total[5m]) > 0.05
        for: 2m
        severity: critical
        labels:
          team: backend
        annotations:
          summary: "High error rate on {{ $labels.service }}"
          description: "5xx rate > 5% for 2 minutes"
          runbook: "https://wiki/runbooks/high-error-rate"
```

Place rule files in `config/rules/` and call `POST /api/v1/alerts/rules/reload` to hot-reload.

---

## Authentication

**Bearer JWT:**
```bash
curl -H "Authorization: Bearer <token>" http://localhost:8080/api/v1/alerts
```

**API Key:**
```bash
curl -H "X-API-Key: <key>" http://localhost:8080/api/v1/logs
```

---

## Multi-Tenancy

Send `X-Tenant-ID: <tenant>` header on every request. All data is scoped per tenant.

```bash
curl -H "X-Tenant-ID: tenant-a" -X POST http://localhost:8080/api/v1/logs \
  -d '{"level":"info","message":"hello","source":"app"}'
```

---

## Tech Stack

| Component | Technology |
|---|---|
| Language | Go 1.22 |
| Router | chi v5 |
| Logger | uber/zap + lumberjack |
| Tracing | OpenTelemetry SDK (OTLP/gRPC → Tempo) |
| Metrics | Prometheus client_golang |
| Config | Viper |
| Auth | JWT (golang-jwt/jwt) |
| Streaming | Kafka (segmentio/kafka-go) |
| Cache/State | Redis (go-redis/v9) |
| Database | PostgreSQL (pgx/v5) |
| Log storage | Grafana Loki |
| Trace storage | Grafana Tempo |
| Visualization | Grafana |
| Container | Docker / Kubernetes |

---

## License

MIT — see LICENSE
