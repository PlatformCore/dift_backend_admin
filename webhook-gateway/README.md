# webhook-gateway-service

รับ webhook จาก Cloudflare / Payment / LINE / GitHub แล้วกระจายเข้า NATS JetStream

## Architecture

```
Internet
   │
   ▼
┌──────────────────────────────────────────────────────────┐
│                    HTTP Server (:8080)                    │
│  middleware: RealIP → RequestID → Logger → RateLimit     │
└──────────┬───────────────────────────────────────────────┘
           │  routes
     ┌─────┴──────┬──────────────┬────────────┐
     ▼            ▼              ▼            ▼
/webhooks/   /webhooks/    /webhooks/   /webhooks/
cloudflare    payment         line        github
     │            │              │            │
     └────────────┴──────────────┴────────────┘
                        │
                   provider.Base
                        │
              ┌─────────┴──────────┐
              │                    │
           Verifier           Normaliser
         (HMAC-SHA256)    (→ WebhookEvent)
              │                    │
              └─────────┬──────────┘
                        │
                   Dispatcher
                        │
          ┌─────────────┼─────────────┐
          ▼             ▼             ▼
  webhooks.          webhooks.     webhooks.
  <src>.<type>       <src>.all       all
          │
          ▼
   NATS JetStream (stream: WEBHOOKS)
```

## NATS Subject Pattern

| Pattern | Example | Use |
|---|---|---|
| `webhooks.<src>.<type>` | `webhooks.github.push` | ผู้ consume เฉพาะ event |
| `webhooks.<src>.all` | `webhooks.payment.all` | ผู้ consume ทุก event ของ source |
| `webhooks.all` | `webhooks.all` | audit log / catch-all |

## Environment Variables

| Variable | Required | Default | Description |
|---|---|---|---|
| `WHG_NATS_URL` | ✅ | - | NATS server URL |
| `WHG_ADDR` | | `:8080` | HTTP listen address |
| `WHG_NATS_STREAM` | | `WEBHOOKS` | JetStream stream name |
| `WHG_NATS_REPLICAS` | | `1` | JetStream replicas |
| `WHG_RATE_LIMIT_RPS` | | `500` | Requests/sec (global) |
| `WHG_RATE_LIMIT_BURST` | | `1000` | Burst size |
| `WHG_CF_ENABLED` | | `false` | Enable Cloudflare provider |
| `WHG_CF_WEBHOOK_SECRET` | if CF enabled | - | Cloudflare signing secret |
| `WHG_CF_ACCOUNT_ID` | | - | Cloudflare account ID |
| `WHG_PAYMENT_ENABLED` | | `false` | Enable Payment provider |
| `WHG_PAYMENT_SIGNING_KEY` | if Pay enabled | - | Payment signing key |
| `WHG_PAYMENT_GATEWAY` | | `generic` | "stripe" / "omise" / "2c2p" |
| `WHG_LINE_ENABLED` | | `false` | Enable LINE provider |
| `WHG_LINE_CHANNEL_SECRET` | if LINE enabled | - | LINE channel secret |
| `WHG_LINE_BOT_USER_ID` | | - | LINE bot user ID |
| `WHG_GITHUB_ENABLED` | | `false` | Enable GitHub provider |
| `WHG_GITHUB_WEBHOOK_SECRET` | if GH enabled | - | GitHub webhook secret |
| `LOG_LEVEL` | | `info` | `debug` / `info` |

## Quick Start

```bash
# Run NATS with JetStream
docker run -d --name nats -p 4222:4222 nats -js

# Run gateway
WHG_NATS_URL=nats://localhost:4222 \
WHG_GITHUB_ENABLED=true \
WHG_GITHUB_WEBHOOK_SECRET=my-secret \
go run ./main.go

# Subscribe to all webhooks
nats sub "webhooks.>"
```

## Folder Structure

```
webhook-gateway/
├── main.go
├── Dockerfile
├── go.mod
└── internal/
    ├── config/       config.go         — typed env loading
    ├── dispatcher/   dispatcher.go     — NATS subject routing
    ├── event/        event.go          — canonical event envelope
    ├── gateway/      gateway.go        — top-level orchestrator ← engine heart
    ├── health/       health.go         — /healthz /readyz
    ├── logger/       logger.go         — slog JSON logger
    ├── middleware/   middleware.go     — logger / recovery / rate-limit
    ├── provider/
    │   ├── provider.go               — interface + Base handler
    │   ├── github.go                 — GitHub HMAC-SHA256
    │   ├── line.go                   — LINE channel-secret
    │   └── cloudflare_payment.go    — Cloudflare + Payment
    └── publisher/    nats.go          — NATS JetStream publisher
```

## Adding a New Provider

1. สร้างไฟล์ใหม่ใน `internal/provider/myprovider.go`
2. implement `Verifier` interface
3. implement `Normaliser` interface  
4. embed `*Base` แล้ว implement `Provider` interface
5. เพิ่ม config ใน `internal/config/config.go`
6. wire ใน `internal/gateway/gateway.go` → `buildProviders()`
