VERSION ?= $(shell git describe --tags --always --dirty --exclude 'egress/*' 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null)
DATE ?= $(shell git log -1 --format=%cI 2>/dev/null)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

# Keep GOLANGCI_LINT_VERSION in sync with .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := v2.15.0
# Keep GORELEASER_VERSION in sync with .github/workflows/release.yml.
GORELEASER_VERSION := v2.20.6
GORELEASER ?= goreleaser

.PHONY: build test test-docker e2e lint update-golden tidy-check egress-image release-snapshot

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/fctl ./cmd/fctl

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

# The release archives for every target, built locally into dist/ and never
# published (.goreleaser.yaml). Needs GoReleaser $(GORELEASER_VERSION):
#   go install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
release-snapshot:
	$(GORELEASER) release --snapshot --clean
