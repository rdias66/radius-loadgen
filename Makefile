MODULE  := github.com/rdias66/radius-loadgen
BINARY  := radius-loadgen
SEED    := radius-seed
API     := radius-api
GO      := go
BIN     := bin

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -ldflags "-X main.Version=$(VERSION)"

.PHONY: all build api test lint bench seed run help

all: build api

## build: Compile cmd/loadgen → bin/radius-loadgen
build:
	@mkdir -p $(BIN)
	$(GO) build $(LDFLAGS) -o $(BIN)/$(BINARY) ./cmd/loadgen

## api: Compile cmd/api → bin/radius-api
api:
	@mkdir -p $(BIN)
	$(GO) build $(LDFLAGS) -o $(BIN)/$(API) ./cmd/api

## test: Run all tests with race detector and coverage
test:
	$(GO) test -race -count=1 -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out

## lint: Run golangci-lint
lint:
	golangci-lint run ./...

## bench: Run benchmarks with memory profiling (5 runs)
bench:
	$(GO) test -bench=. -benchmem -count=5 ./...

## seed: Build cmd/seed and run it (pass args via ARGS="--count 100 ...")
seed:
	@mkdir -p $(BIN)
	$(GO) build $(LDFLAGS) -o $(BIN)/$(SEED) ./cmd/seed
	$(BIN)/$(SEED) $(ARGS)

## run: Build and run cmd/loadgen
run: build
	$(BIN)/$(BINARY)

## vet: Run go vet across all packages
vet:
	$(GO) vet ./...

## tidy: Tidy and verify the module graph
tidy:
	$(GO) mod tidy
	$(GO) mod verify

## clean: Remove build artifacts and coverage output
clean:
	rm -rf $(BIN)/
	rm -f coverage.out coverage.html

## help: Print this help message
help:
	@echo "Usage: make [target]"
	@sed -n 's/^##//p' $(MAKEFILE_LIST) | column -t -s ':' | sed -e 's/^/ /'
