VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Keep GOLANGCI_LINT_VERSION in sync with .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := v2.15.0

.PHONY: build test test-docker lint update-golden tidy-check

build:
	go build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/fctl ./cmd/fctl

test:
	go test -race ./...

# Integration tests against the local Docker daemon (docs/sandbox.md).
test-docker:
	go test -race -tags docker ./...

lint:
	go vet ./...
	go vet -tags docker,live,e2e ./...
	golangci-lint run
	golangci-lint run --build-tags docker,live,e2e

update-golden:
	FCTL_UPDATE_GOLDEN=1 go test ./...

tidy-check:
	go mod tidy -diff
