# fctl's egress proxy (internal/egress, docs/network.md). Built from the
# repository root:
#
#   docker build -f images/egress/Dockerfile .      (or: make egress-image)
#
# Published multi-arch as ghcr.io/ringmaster217/fctl-egress by
# .github/workflows/egress-image.yml on egress/v* tags, and pinned by digest in
# pkg/sandbox/egress.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/egress ./internal/egress
COPY cmd/fctl-egress ./cmd/fctl-egress
COPY pkg/netpol ./pkg/netpol
RUN CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o /out/fctl-egress ./cmd/fctl-egress && \
    mkdir /empty

FROM scratch
COPY --from=build /out/fctl-egress /fctl-egress
# The configuration directory must exist and belong to the proxy user, so
# fctl can copy config.json into it before the container starts.
COPY --from=build --chown=65532:65532 /empty /etc/fctl-egress
USER 65532:65532
EXPOSE 3128
ENTRYPOINT ["/fctl-egress"]
