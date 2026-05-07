# ── Build stage ───────────────────────────────────────────────────────────────
FROM golang:1.22-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /build

# Cache dependencies first
COPY go.mod go.sum ./
RUN go mod download

# Copy source
COPY . .

# Build with optimisations
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build \
      -ldflags="-s -w -X main.version=$(git describe --tags --always --dirty)" \
      -trimpath \
      -o ocs \
      ./cmd/

# ── Runtime stage ─────────────────────────────────────────────────────────────
FROM scratch

# CA certs for HTTPS outbound calls
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
# Timezone data
COPY --from=builder /usr/share/zoneinfo /usr/share/zoneinfo
# Binary
COPY --from=builder /build/ocs /ocs

# Non-root user
USER 65534:65534

EXPOSE 8080 9090

ENTRYPOINT ["/ocs"]
