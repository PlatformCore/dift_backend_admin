# Makefile — Development and CI/CD tasks for ride-admin-service

.PHONY: help build run test lint migrate proto docker clean

APP      = ride-admin-service
BINARY   = ./bin/$(APP)
CMD      = ./cmd/server
VERSION  = $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
BUILD_AT = $(shell date -u +%Y%m%dT%H%M%S)
LDFLAGS  = -ldflags "-w -s -X main.Version=$(VERSION) -X main.BuildTime=$(BUILD_AT)"

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'

# ─── Build ────────────────────────────────────────────────────────────────────

build: ## Build the binary
	@mkdir -p bin
	CGO_ENABLED=0 go build $(LDFLAGS) -o $(BINARY) $(CMD)
	@echo "✓ Built $(BINARY)"

run: ## Run in development mode
	go run $(CMD)/main.go

run-race: ## Run with race detector
	go run -race $(CMD)/main.go

# ─── Testing ──────────────────────────────────────────────────────────────────

test: ## Run all tests
	go test ./... -timeout 60s -v

test-unit: ## Run unit tests only (no integration)
	go test ./... -short -timeout 30s

test-cover: ## Run tests with coverage report
	go test ./... -coverprofile=coverage.out -covermode=atomic
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report: coverage.html"

test-race: ## Run tests with race detector
	go test -race ./... -timeout 60s

bench: ## Run benchmarks
	go test ./... -bench=. -benchmem -run=^$$

# ─── Code Quality ─────────────────────────────────────────────────────────────

lint: ## Run golangci-lint
	golangci-lint run ./... --timeout 5m

fmt: ## Format code
	gofmt -w .
	goimports -w .

vet: ## Run go vet
	go vet ./...

tidy: ## Tidy go modules
	go mod tidy

# ─── Protobuf ─────────────────────────────────────────────────────────────────

proto: ## Compile proto files (requires buf)
	buf generate
	@echo "✓ Proto compiled"

proto-lint: ## Lint proto files
	buf lint

# ─── Database ─────────────────────────────────────────────────────────────────

migrate-up: ## Run all pending migrations
	migrate -path ./migrations -database "$(DATABASE_URL)" up

migrate-down: ## Rollback last migration
	migrate -path ./migrations -database "$(DATABASE_URL)" down 1

migrate-status: ## Show migration status
	migrate -path ./migrations -database "$(DATABASE_URL)" version

migrate-create: ## Create a new migration (use: make migrate-create NAME=add_feature)
	migrate create -ext sql -dir ./migrations -seq $(NAME)

# ─── Docker ───────────────────────────────────────────────────────────────────

docker-build: ## Build Docker image
	docker build -t $(APP):$(VERSION) -t $(APP):latest .

docker-run: ## Run with docker-compose (full stack)
	docker-compose up -d

docker-down: ## Stop docker-compose stack
	docker-compose down

docker-logs: ## Follow service logs
	docker-compose logs -f admin-service

docker-ps: ## Show running containers
	docker-compose ps

# ─── Development Helpers ──────────────────────────────────────────────────────

deps: ## Install development dependencies
	go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	go install golang.org/x/tools/cmd/goimports@latest
	go install github.com/bufbuild/buf/cmd/buf@latest
	go install github.com/golang-migrate/migrate/v4/cmd/migrate@latest

gen-mock: ## Generate mocks for testing (requires mockgen)
	go generate ./...

seed: ## Seed the database with test data
	go run ./scripts/seed/main.go

clean: ## Remove build artifacts
	rm -rf bin/ coverage.out coverage.html
	docker-compose down -v 2>/dev/null || true

# ─── CI ───────────────────────────────────────────────────────────────────────

ci: tidy vet lint test-race ## Run full CI pipeline locally
	@echo "✓ CI checks passed"

release: ci docker-build ## Build and push release (set REGISTRY env var)
	docker tag $(APP):$(VERSION) $(REGISTRY)/$(APP):$(VERSION)
	docker push $(REGISTRY)/$(APP):$(VERSION)
	docker push $(REGISTRY)/$(APP):latest
	@echo "✓ Released $(VERSION)"
