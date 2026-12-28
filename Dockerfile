# syntax=docker/dockerfile:1

# Multi-stage build: React bundle -> Go binary (embeds the bundle) -> slim runtime.
# The image contract is unchanged: non-root uid 10001, port 7070, SQLite volume at
# /app/app/db, /health endpoint, same environment variables as the Python image.

ARG NODE_IMAGE=node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e
ARG GO_IMAGE=golang:1.26-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0
ARG RUNTIME_IMAGE=debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c

# Accepted for release-pipeline compatibility; unused by these stages.
ARG COMMIT_SHA=unknown
ARG BUILD_DATE=unknown

FROM ${NODE_IMAGE} AS web-builder
WORKDIR /build
COPY web/package.json web/package-lock.json ./web/
RUN cd web && npm ci --no-audit --no-fund
COPY web ./web
RUN cd web && npm run build

FROM ${GO_IMAGE} AS go-builder
WORKDIR /build
COPY server/go.mod server/go.sum ./server/
RUN cd server && go mod download
COPY server ./server
# Embed the production SPA bundle into the binary.
COPY --from=web-builder /build/web/dist ./server/webui/dist
RUN cd server \
 && CGO_ENABLED=0 GOFLAGS=-trimpath \
    go build -ldflags "-s -w" -o /out/finances-tracker ./cmd/server

FROM ${RUNTIME_IMAGE} AS runtime
RUN apt-get update \
 && apt-get install -y --no-install-recommends curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*

RUN adduser --disabled-password --gecos "" --home /nonroot --uid 10001 appuser

WORKDIR /app
COPY --from=go-builder /out/finances-tracker /usr/local/bin/finances-tracker

ENV DATABASE_FOLDER=/app/app/db
RUN mkdir -p /app/app/db && chown -R appuser:appuser /app
USER appuser

ENV PORT=7070
EXPOSE 7070

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${PORT}/health" || exit 1

CMD ["sh", "-c", "exec /usr/local/bin/finances-tracker"]
