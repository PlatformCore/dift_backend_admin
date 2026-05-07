# storage-media-service

Production-grade media service in Go.  
Supports **S3 · R2 · GCS · Azure Blob · Firebase Storage · Local FS · Memory**.

---

## Architecture

```
cmd/server/                  ← Entry point, graceful shutdown, DI wiring
internal/
  config/                    ← Viper config + validation for all providers
  model/                     ← Domain types
  storage/
    interface.go             ← Provider-agnostic Adapter interface
    factory.go               ← NewAdapter() factory
    s3/                      ← AWS S3 implementation
    r2/                      ← Cloudflare R2 (wraps S3 adapter)
    gcs/                     ← Google Cloud Storage
    azure/                   ← Azure Blob Storage
    firebase/                ← Firebase Storage (wraps GCS)
    local/                   ← Local filesystem (dev / self-hosted)
    memory/                  ← In-memory (unit tests)
  upload/                    ← Upload engine + HTTP handlers
  image/                     ← Decode → resize → watermark → encode pipeline
  signedurl/                 ← Storage-native presign + HMAC app-level signed URLs
  queue/                     ← Redis sorted-set job queue + DLQ + visibility timeout
  repository/                ← MediaObject + UploadSession persistence (interface + in-memory impl)
  circuitbreaker/            ← Circuit breaker wrapping any Adapter
  retry/                     ← Exponential backoff + jitter wrapping any Adapter
  health/                    ← /healthz · /readyz · /health/deep
  metrics/                   ← Prometheus counters/histograms
  middleware/                ← Logger · recover · CORS · rate limiter · JWT
  telemetry/                 ← OpenTelemetry tracing (OTLP export)
pkg/
  errors/                    ← Typed error codes
  logger/                    ← Zerolog wrapper
  validator/                 ← Upload/key/dimension validation
  crypto/                    ← SHA-256, random helpers
```

---

## Providers

| Provider | `storage.provider` | Notes |
|----------|-------------------|-------|
| AWS S3 | `s3` | Full multipart, presign, SSE |
| Cloudflare R2 | `r2` | S3-compatible, no ACLs |
| Google Cloud Storage | `gcs` | Signed URLs via GCS V4 |
| Azure Blob Storage | `azure` | Block blob, SAS tokens |
| Firebase Storage | `firebase` | Backed by GCS, Firebase Admin SDK |
| Local Filesystem | `local` | Dev/self-hosted, HMAC signed URLs |
| In-Memory | `memory` | Unit tests, zero deps |

Switch providers by changing one env var:
```
STORAGE_MEDIA_STORAGE_PROVIDER=gcs
```

---

## Resilience Stack

Every storage call passes through:

```
HTTP Handler
    ↓
Circuit Breaker  ← opens after N consecutive failures
    ↓
Retry            ← exponential backoff + jitter, skips 4xx
    ↓
Storage Adapter  ← provider implementation
```

---

## API

### Upload

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/v1/media/upload` | Direct upload (multipart/form-data) |
| POST | `/api/v1/media/upload/initiate` | Presigned PUT or start multipart |
| POST | `/api/v1/media/upload/{id}/part/{n}` | Upload part |
| POST | `/api/v1/media/upload/{id}/complete` | Complete multipart |
| DELETE | `/api/v1/media/upload/{id}?key=...` | Abort multipart |
| GET | `/api/v1/media/upload/{id}/status?key=...` | Upload status |

### Signed URLs

```
POST /api/v1/media/signed-url
{ "storage_key": "uploads/photo.jpg", "operation": "get", "expires_in": "1h" }
```

### Image Transform

```
POST /api/v1/media/transform
{
  "source_key": "uploads/photo.jpg",
  "async": false,
  "transforms": [
    { "width": 800, "format": "webp", "quality": 85, "mode": "inside" }
  ]
}
```

### Health

| Path | Description |
|------|-------------|
| `/healthz` | Liveness — always 200 |
| `/readyz` | Readiness — checks storage + Redis |
| `/health/deep` | Deep check with latencies |
| `/metrics` | Prometheus metrics |

---

## Config

All config via `config/config.yaml` **or** env `STORAGE_MEDIA_*`:

```bash
STORAGE_MEDIA_STORAGE_PROVIDER=r2
STORAGE_MEDIA_STORAGE_BUCKET=my-bucket
STORAGE_MEDIA_STORAGE_ACCOUNT_ID=xxx
STORAGE_MEDIA_STORAGE_ACCESS_KEY_ID=xxx
STORAGE_MEDIA_STORAGE_SECRET_ACCESS_KEY=xxx
STORAGE_MEDIA_AUTH_SIGNED_URL_SECRET=supersecret
STORAGE_MEDIA_REDIS_ADDR=localhost:6379
```

---

## Running

```bash
# Local dev (local storage + Redis via Docker)
docker compose up redis
make run

# Full stack with Jaeger tracing
docker compose --profile tracing up

# With MinIO (S3-compatible)
docker compose --profile minio up

# Tests
make test

# Build binary
make build

# Docker
make docker-build && make docker-run
```

---

## Metrics (Prometheus)

| Metric | Labels |
|--------|--------|
| `media_uploads_total` | `content_type`, `status` |
| `media_upload_bytes_total` | `content_type` |
| `media_upload_duration_seconds` | `content_type` |
| `media_images_processed_total` | `operation`, `format`, `status` |
| `media_image_processing_duration_seconds` | `operation` |
| `media_signed_urls_generated_total` | `operation` |
| `media_queue_depth` | — |
| `media_objects_deleted_total` | — |

---

## Extending

- **Database**: implement `repository.MediaRepository` with Postgres/Firestore/etc.
- **Auth**: wire `RequireAuth` middleware on protected routes
- **gRPC**: generate from `proto/` (add your `.proto` files)
- **CDN purge**: hook `DeleteObject` → call Cloudflare/CloudFront purge API
- **New provider**: implement `storage.Adapter` interface, register in `factory.go`
