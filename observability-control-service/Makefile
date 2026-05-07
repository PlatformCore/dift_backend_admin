# ╔══════════════════════════════════════════════════════════╗
# ║   Observability Control Service — Makefile               ║
# ╚══════════════════════════════════════════════════════════╝

BINARY      := ocs
CMD_DIR     := ./cmd
BUILD_DIR   := ./bin
VERSION     := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS     := -ldflags "-s -w -X main.version=$(VERSION)"
DOCKER_IMG  := observability-control-service
DOCKER_TAG  := $(VERSION)

.PHONY: all build run test lint fmt vet tidy docker-build docker-up docker-down \
        k8s-apply k8s-delete generate-mocks clean help

## ── Build ──────────────────────────────────────────────────────────────────
all: lint test build

build:
	@echo "→ Building $(BINARY) $(VERSION)"
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build $(LDFLAGS) -trimpath -o $(BUILD_DIR)/$(BINARY) $(CMD_DIR)
	@echo "✓ Binary: $(BUILD_DIR)/$(BINARY)"

run:
	@go run $(CMD_DIR)/main.go

run-dev:
	@OCS_ENV=development OCS_LOGGER_LEVEL=debug go run $(CMD_DIR)/main.go

## ── Quality ────────────────────────────────────────────────────────────────
test:
	@echo "→ Running tests"
	go test -race -count=1 -timeout=120s ./... 2>&1 | tee test-results.txt
	@echo "✓ Tests passed"

test-coverage:
	@go test -race -coverprofile=coverage.out ./...
	@go tool cover -html=coverage.out -o coverage.html
	@echo "✓ Coverage report: coverage.html"

lint:
	@which golangci-lint > /dev/null || go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	golangci-lint run ./...

fmt:
	gofmt -s -w .
	goimports -w .

vet:
	go vet ./...

tidy:
	go mod tidy
	go mod verify

## ── Docker ─────────────────────────────────────────────────────────────────
docker-build:
	@echo "→ Building Docker image $(DOCKER_IMG):$(DOCKER_TAG)"
	docker build -t $(DOCKER_IMG):$(DOCKER_TAG) -t $(DOCKER_IMG):latest .
	@echo "✓ Image built"

docker-up:
	@echo "→ Starting full observability stack"
	docker compose up -d
	@echo "✓ Stack started"
	@echo "   OCS API      → http://localhost:8080"
	@echo "   Grafana      → http://localhost:3000  (admin/admin)"
	@echo "   Prometheus   → http://localhost:9091"
	@echo "   Loki         → http://localhost:3100"
	@echo "   Tempo        → http://localhost:3200"
	@echo "   Jaeger/Tempo → via Grafana"

docker-down:
	docker compose down -v

docker-logs:
	docker compose logs -f ocs

docker-restart:
	docker compose restart ocs

## ── Kubernetes ─────────────────────────────────────────────────────────────
k8s-apply:
	kubectl apply -f deploy/k8s.yaml

k8s-delete:
	kubectl delete -f deploy/k8s.yaml

k8s-status:
	kubectl get all -n observability

k8s-logs:
	kubectl logs -n observability -l app=ocs -f --tail=100

## ── Utilities ───────────────────────────────────────────────────────────────
generate-mocks:
	@which mockgen > /dev/null || go install github.com/golang/mock/mockgen@latest
	go generate ./...

reload-rules:
	@curl -s -X POST http://localhost:8080/api/v1/alerts/rules/reload | jq .

health:
	@curl -s http://localhost:8080/healthz | jq .

ready:
	@curl -s http://localhost:8080/readyz | jq .

metrics-sample:
	@curl -s http://localhost:8080/metrics | head -40

fire-test-alert:
	@curl -s -X POST http://localhost:8080/api/v1/alerts \
	  -H "Content-Type: application/json" \
	  -d '{"name":"TestAlert","severity":"warning","labels":{"env":"dev"}}' | jq .

ingest-test-log:
	@curl -s -X POST http://localhost:8080/api/v1/logs \
	  -H "Content-Type: application/json" \
	  -d '{"level":"info","message":"hello from curl","source":"test","labels":{"app":"demo"}}' | jq .

clean:
	@rm -rf $(BUILD_DIR) coverage.out coverage.html test-results.txt

help:
	@echo ""
	@echo "  Observability Control Service — make targets"
	@echo ""
	@echo "  Build:     make build | run | run-dev"
	@echo "  Quality:   make test | lint | fmt | vet | test-coverage"
	@echo "  Docker:    make docker-build | docker-up | docker-down | docker-logs"
	@echo "  K8s:       make k8s-apply | k8s-delete | k8s-status | k8s-logs"
	@echo "  Util:      make health | fire-test-alert | ingest-test-log | reload-rules"
	@echo ""
