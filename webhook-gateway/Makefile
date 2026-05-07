.PHONY: run build test lint docker up down logs nats-sub dlq-list dlq-retry

# ── Development ───────────────────────────────────────────────────────────────

run:
	WHG_NATS_URL=nats://localhost:4222 \
	WHG_REDIS_ADDR=localhost:6379 \
	WHG_GITHUB_ENABLED=true \
	WHG_GITHUB_WEBHOOK_SECRET=dev-secret \
	LOG_LEVEL=debug \
	go run ./main.go

build:
	CGO_ENABLED=0 go build -ldflags="-s -w" -trimpath -o bin/gateway ./main.go

test:
	go test -race -count=1 ./...

lint:
	golangci-lint run ./...

# ── Docker ────────────────────────────────────────────────────────────────────

docker:
	docker build -t webhook-gateway:dev .

up:
	docker compose up -d
	@echo ""
	@echo "  Gateway:    http://localhost:8080"
	@echo "  Admin API:  http://localhost:9090"
	@echo "  Prometheus: http://localhost:9091"
	@echo "  Grafana:    http://localhost:3000  (admin/admin)"
	@echo "  Jaeger:     http://localhost:16686"
	@echo ""

down:
	docker compose down

logs:
	docker compose logs -f gateway

# ── NATS ─────────────────────────────────────────────────────────────────────

nats-sub:
	nats sub "webhooks.>" --server nats://localhost:4222

nats-sub-github:
	nats sub "webhooks.github.>" --server nats://localhost:4222

nats-stream-info:
	nats stream info WEBHOOKS --server nats://localhost:4222

# ── Admin API ─────────────────────────────────────────────────────────────────

dlq-list:
	curl -s http://localhost:9090/admin/dlq | jq .

dlq-retry:
	curl -s -X POST "http://localhost:9090/admin/dlq/retry?limit=10" | jq .

dlq-flush:
	curl -s -X DELETE http://localhost:9090/admin/dlq | jq .

# ── Test webhooks ─────────────────────────────────────────────────────────────

test-github:
	@BODY='{"ref":"refs/heads/main","repository":{"full_name":"org/repo"},"sender":{"login":"dev"}}'; \
	SIG=$$(echo -n "$$BODY" | openssl dgst -sha256 -hmac "dev-secret" | awk '{print $$2}'); \
	curl -s -X POST http://localhost:8080/webhooks/github \
	  -H "Content-Type: application/json" \
	  -H "X-GitHub-Event: push" \
	  -H "X-GitHub-Delivery: test-$$(date +%s)" \
	  -H "X-Hub-Signature-256: sha256=$$SIG" \
	  -d "$$BODY" | jq .
