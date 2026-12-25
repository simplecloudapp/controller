# syntax=docker/dockerfile:1

FROM golang:1.26.10-alpine3.23 AS builder

WORKDIR /app

RUN apk add --no-cache git

COPY go.mod go.sum ./

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download && \
    go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

COPY . .

# The OpenAPI spec is not regenerated here: the binary embeds the committed
# internal/web/docs/swagger.json, which make check verifies is current.

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    sqlc generate && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/controller ./cmd/...

# Published as platform-controller-migrations; build with --target migrations.
# CI installs the same dbmate version in .depot/workflows/build.yml.
FROM ghcr.io/amacneil/dbmate:2.37.0 AS migrations

RUN apk add --no-cache curl

COPY db/migrations/*.sql /migrations/postgres/
COPY deployment/clickhouse/migrations/*.sql /migrations/clickhouse/
COPY scripts/migrate.sh /usr/local/bin/migrate

ENTRYPOINT ["/usr/local/bin/migrate"]

FROM gcr.io/distroless/static-debian12

ARG COMMIT_SHA=unknown
ARG SERVICE_VERSION
ENV COMMIT_SHA=${COMMIT_SHA}
ENV SERVICE_VERSION=${SERVICE_VERSION}

COPY --from=builder /app/controller /controller

ENTRYPOINT ["/controller"]
