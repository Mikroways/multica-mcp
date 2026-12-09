# syntax=docker/dockerfile:1

# Build stage: static binary, without cgo.
FROM docker.io/library/golang:1.27.5-trixie@sha256:523e75d7317f946a01ec5c2be132f9b54a7440a23c82cc1c05410652921e8001 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/multica-mcp ./cmd/multica-mcp

# Final stage: distroless, non-root user (65532).
FROM gcr.io/distroless/static-debian13:nonroot@sha256:89e00a7e78df216bcbf495e7f43135f03ddbd3e98024a4104731872d6c8cf3c6
COPY --from=build /out/multica-mcp /multica-mcp
USER 65532:65532
# 8080: /mcp and /.well-known/oauth-protected-resource (public).
# 9090: /healthz, /readyz and /metrics (internal).
EXPOSE 8080 9090
ENTRYPOINT ["/multica-mcp"]
