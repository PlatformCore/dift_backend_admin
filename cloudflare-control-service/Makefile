BINARY     := server
BUILD_DIR  := bin
CMD_DIR    := ./cmd/server
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS    := -ldflags "-s -w -X main.version=$(VERSION)"

.PHONY: build run dev lint test tidy docker up down clean

## build: compile binary
build:
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY) $(CMD_DIR)
	@echo "✓ built $(BUILD_DIR)/$(BINARY) [$(VERSION)]"

## run: run the service
run: build
	./$(BUILD_DIR)/$(BINARY) --config config/config.yaml

## dev: run with hot-reload (requires air)
dev:
	air -c .air.toml

## lint: run golangci-lint
lint:
	golangci-lint run ./...

## test: run tests with race detector
test:
	go test -race -count=1 -timeout 120s ./...

## tidy: tidy modules
tidy:
	go mod tidy

## docker: build Docker image
docker:
	docker build -t cloudflare-control-service:$(VERSION) .

## up: start all services via docker-compose
up:
	docker-compose up -d

## down: stop all services
down:
	docker-compose down

## clean: remove build artifacts
clean:
	rm -rf $(BUILD_DIR)

## help: print this help
help:
	@grep -E '^## ' Makefile | sed 's/## //'
