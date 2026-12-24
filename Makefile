VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Keep GOLANGCI_LINT_VERSION in sync with .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := v2.15.0

.PHONY: build test test-docker e2e lint update-golden tidy-check egress-image

build:
	go build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/fctl ./cmd/fctl

test:
	go test -race ./...

# Integration tests against the local Docker daemon (docs/sandbox.md).
test-docker:
	go test -race -tags docker ./...

# End-to-end acceptance against a real GitHub repository, Claude Code and
# Docker (testdata/e2e/README.md). Never part of make test, which only checks
# the e2e factories.
e2e:
	go test -tags e2e -count=1 -timeout 270m -v ./internal/e2e/

lint:
	go vet ./...
	go vet -tags docker,live,e2e ./...
	golangci-lint run
	golangci-lint run --build-tags docker,live,e2e

update-golden:
	FCTL_UPDATE_GOLDEN=1 go test ./...

tidy-check:
	go mod tidy -diff

# The egress proxy image for the local platform (images/egress/README.md).
# Prints the image ID; FCTL_EGRESS_IMAGE=<id> makes fctl use it.
egress-image:
	docker build -q -f images/egress/Dockerfile -t fctl-egress:dev .
