.PHONY: build run test lint tidy docker-build docker-run

BINARY   := media-service
CMD      := ./cmd/server
VERSION  := $(shell git describe --tags --always 2>/dev/null || echo "dev")
LDFLAGS  := -ldflags "-w -s -X main.version=$(VERSION)"

# ── Dev ──────────────────────────────────────────────────────────────────────
build:
	go build $(LDFLAGS) -o bin/$(BINARY) $(CMD)

run:
	go run $(CMD)

run-watch:
	air -c .air.toml

# ── Quality ───────────────────────────────────────────────────────────────────
test:
	go test ./... -race -cover -coverprofile=coverage.out

test-verbose:
	go test ./... -race -v

lint:
	golangci-lint run ./...

tidy:
	go mod tidy

# ── Docker ────────────────────────────────────────────────────────────────────
docker-build:
	docker build -t $(BINARY):$(VERSION) .

docker-run:
	docker run --rm -p 8080:8080 \
		-e STORAGE_MEDIA_STORAGE_ACCESS_KEY_ID=$(R2_ACCESS_KEY_ID) \
		-e STORAGE_MEDIA_STORAGE_SECRET_ACCESS_KEY=$(R2_SECRET_ACCESS_KEY) \
		-e STORAGE_MEDIA_AUTH_SIGNED_URL_SECRET=$(SIGNED_URL_SECRET) \
		$(BINARY):$(VERSION)

# ── Proto (if you add gRPC later) ─────────────────────────────────────────────
proto:
	protoc --go_out=. --go-grpc_out=. proto/*.proto
