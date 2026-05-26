# ──────────────────────────────────────────────────────────────────────────────
# EdgeFlow — High-performance edge proxy
# ──────────────────────────────────────────────────────────────────────────────

.DEFAULT_GOAL := help

# Binary output directory
BIN_DIR  := bin
BINARY   := $(BIN_DIR)/edgeflow

# ──────────────────────────────────────────────────────────────────────────────
# Targets
# ──────────────────────────────────────────────────────────────────────────────

.PHONY: build run test test-cover lint clean docker-build help

## build: Compile the edgeflow binary
build:
	@mkdir -p $(BIN_DIR)
	go build -o $(BINARY) ./cmd/edgeflow

## run: Run edgeflow from source
run:
	go run ./cmd/edgeflow

## test: Run all tests with race detection
test:
	go test -v -race ./...

## test-cover: Run tests with coverage report (HTML output)
test-cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report written to coverage.html"

## lint: Run golangci-lint
lint:
	golangci-lint run ./...

## clean: Remove build artifacts and coverage files
clean:
	rm -rf $(BIN_DIR)
	rm -f coverage.out coverage.html

## docker-build: Build the Docker image
docker-build:
	docker build -t edgeflow:latest -f deployments/Dockerfile .

## help: Show this help message
help:
	@echo ""
	@echo "EdgeFlow — Available targets:"
	@echo ""
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## /  /'
	@echo ""
