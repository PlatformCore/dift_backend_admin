# cloudflare-control-service

Enterprise-grade Cloudflare management microservice written in Go.  
Acts as a central control plane — all other microservices call this via REST API instead of touching Cloudflare directly.

---

## Features

| Domain | Capabilities |
|---|---|
| **DNS** | CRUD, bulk create, BIND zone-file import, cache-first reads |
| **SSL / Certificates** | List, upload, inspect expiry |
| **Cache** | Purge everything / files / tags / hosts / prefixes, list cache rules |
| **WAF** | Custom rules CRUD, expression validation |
| **Rate Limit** | Ruleset-based rate limit rules |
| **Workers** | Deploy, delete scripts; routes CRUD; KV / R2 / secret bindings |
| **Pages** | List projects, trigger deployments, rollback |
| **R2** | Create / delete / list buckets, usage stats |
| **Tunnel** | Create tunnels, configure ingress, get token |
| **Access / Zero Trust** | Applications and policies (model-ready) |
| **Audit Log** | Async write, filterable, auto-purge, before/after diff |

---

## Architecture

```
┌────────────────────────────────────────────────────┐
│            cloudflare-control-service              │
│                                                    │
│  Gin HTTP API                                      │
│  ├── JWT / API-Key Auth                           │
│  ├── Per-IP Redis Rate Limiting                   │
│  ├── Zone-scoped Access Control                   │
│  ├── Request ID + Structured Logging              │
│  └── Graceful Shutdown                            │
│                                                    │
│  Services                                          │
│  ├── DNS        (singleflight + Redis cache)      │
│  ├── Cache      (purge batching)                  │
│  ├── WAF        (ruleset auto-create)             │
│  ├── RateLimit  (ruleset auto-create)             │
│  ├── Workers    (concurrent deploy)               │
│  ├── Pages      (deploy + rollback)               │
│  ├── R2         (bucket management)               │
│  └── Tunnel     (ingress config)                  │
│                                                    │
│  Infrastructure                                    │
│  ├── Cloudflare-go client (retry + backoff)       │
│  ├── PostgreSQL (GORM, audit log, state)          │
│  ├── Redis (local cache, rate limit counters)     │
│  └── Async Audit Writer (channel-buffered)        │
└────────────────────────────────────────────────────┘
```

---

## Quick Start

```bash
# 1. Copy and edit config
cp config/config.yaml config/local.yaml
# Fill in CF_API_TOKEN, CF_ACCOUNT_ID, DATABASE_DSN, REDIS_ADDR, JWT_SECRET

# 2. Start infrastructure
docker-compose up -d postgres redis

# 3. Run service
make run

# Or with Docker Compose (all in one)
CF_API_TOKEN=xxx CF_ACCOUNT_ID=yyy JWT_SECRET=zzz make up
```

---

## API Reference

### Authentication

All endpoints require one of:

```
Authorization: Bearer <jwt>
X-API-Key: <api-key>
```

### Base URL

```
http://host:8080/api/v1
```

### DNS

```
GET    /zones/:zoneId/dns                  # list records
POST   /zones/:zoneId/dns                  # create record
POST   /zones/:zoneId/dns/bulk             # bulk create
POST   /zones/:zoneId/dns/import           # import BIND zone file
GET    /zones/:zoneId/dns/:recordId        # get record
PUT    /zones/:zoneId/dns/:recordId        # update record
DELETE /zones/:zoneId/dns/:recordId        # delete record
```

### Cache

```
POST /zones/:zoneId/cache/purge/everything
POST /zones/:zoneId/cache/purge/files        { "urls": [...] }
POST /zones/:zoneId/cache/purge/tags         { "tags": [...] }
POST /zones/:zoneId/cache/purge/hosts        { "hosts": [...] }
POST /zones/:zoneId/cache/purge/prefixes     { "prefixes": [...] }
GET  /zones/:zoneId/cache/rules
```

### WAF

```
GET    /zones/:zoneId/waf/rules
POST   /zones/:zoneId/waf/rules
PUT    /zones/:zoneId/waf/rulesets/:rulesetId/rules/:ruleId
DELETE /zones/:zoneId/waf/rulesets/:rulesetId/rules/:ruleId
POST   /zones/:zoneId/waf/validate           { "expression": "..." }
```

### Rate Limit

```
GET    /zones/:zoneId/rate-limits
POST   /zones/:zoneId/rate-limits
DELETE /zones/:zoneId/rate-limits/rulesets/:rulesetId/rules/:ruleId
```

### Workers

```
GET    /account/workers/scripts
POST   /account/workers/scripts              # deploy
DELETE /account/workers/scripts/:scriptName

GET    /zones/:zoneId/workers/routes
POST   /zones/:zoneId/workers/routes
DELETE /zones/:zoneId/workers/routes/:routeId
```

### Pages

```
GET  /account/pages/projects
GET  /account/pages/projects/:projectName
GET  /account/pages/projects/:projectName/deployments
POST /account/pages/projects/:projectName/deployments
POST /account/pages/projects/:projectName/deployments/:deploymentId/rollback
```

### R2

```
GET    /account/r2/buckets
POST   /account/r2/buckets
DELETE /account/r2/buckets/:bucketName
GET    /account/r2/buckets/:bucketName/usage
```

### Tunnels

```
GET    /account/tunnels
POST   /account/tunnels
DELETE /account/tunnels/:tunnelId
GET    /account/tunnels/:tunnelId/token
PUT    /account/tunnels/:tunnelId/ingress
```

### Audit Log

```
GET /api/v1/audit?service=dns&action=create&zone_id=...&from=...&to=...&limit=50&offset=0
```

---

## CI/CD Integration

Use an API key in your pipeline:

```bash
# Purge cache after deploy
curl -X POST https://cf-ctrl.internal/api/v1/zones/$ZONE_ID/cache/purge/everything \
  -H "X-API-Key: $CF_CTRL_API_KEY"

# Deploy a Worker
curl -X POST https://cf-ctrl.internal/api/v1/account/workers/scripts \
  -H "X-API-Key: $CF_CTRL_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"script_name":"my-worker","script":"addEventListener(...)","is_module":false}'
```

---

## Performance Highlights

- **Singleflight** — concurrent identical CF API reads are coalesced into one real HTTP call
- **Redis cache** — DNS records / rules cached with configurable TTL
- **Retry + exponential backoff** — automatic retry on 429 / 5xx from Cloudflare
- **Async audit writer** — buffered channel (2048) prevents audit writes from blocking request handlers
- **Bulk DNS** — up to 5 concurrent CF API calls per bulk operation
- **Scratch Docker image** — final image is ~8MB

---

## Environment Variables

| Variable | Description |
|---|---|
| `CF_API_TOKEN` | Cloudflare API token (preferred) |
| `CF_ACCOUNT_ID` | Cloudflare Account ID |
| `DATABASE_DSN` | PostgreSQL DSN |
| `REDIS_ADDR` | Redis address (host:port) |
| `JWT_SECRET` | JWT signing secret (min 32 chars) |
