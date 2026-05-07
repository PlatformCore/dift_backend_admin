# Dockerfile — Multi-stage production build for ride-admin-service
# Final image: ~15MB (scratch base)

# ─── Stage 1: Build ──────────────────────────────────────────────────────────
FROM golang:1.22-alpine AS builder

WORKDIR /app

# Install build dependencies
RUN apk add --no-cache git ca-certificates tzdata

# Cache go modules layer
COPY go.mod go.sum ./
RUN go mod download

# Copy source
COPY . .

# Build — static binary, no CGO (needed for scratch base)
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-w -s -X main.Version=$(git describe --tags --always) -X main.BuildTime=$(date -u +%Y%m%dT%H%M%S)" \
    -o /app/admin-service \
    ./cmd/server

# ─── Stage 2: Security scan (optional, remove if not needed) ─────────────────
FROM aquasec/trivy:latest AS scanner
COPY --from=builder /app/admin-service /app/admin-service
RUN trivy rootfs --exit-code 0 --no-progress /app || true

# ─── Stage 3: Final image ────────────────────────────────────────────────────
FROM scratch

# Copy CA certificates (needed for HTTPS / gRPC TLS)
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

# Copy timezone data
COPY --from=builder /usr/share/zoneinfo /usr/share/zoneinfo

# Copy the binary
COPY --from=builder /app/admin-service /admin-service

# Non-root user (UID 65534 = nobody)
USER 65534

EXPOSE 8080 9090

ENTRYPOINT ["/admin-service"]
