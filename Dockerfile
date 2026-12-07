# syntax=docker/dockerfile:1
# The frontend and Go stages run on the build machine's own platform, so CI
# on amd64 builds the arm64 image without emulating the tests; only the
# runtime stage is the target's.
FROM --platform=$BUILDPLATFORM oven/bun:1.4.4-alpine AS frontend
WORKDIR /build/frontend
COPY frontend/package.json frontend/bun.lock ./
RUN --mount=type=cache,target=/root/.bun/install/cache bun install --frozen-lockfile
COPY frontend/ ./
COPY config/config.json /build/config/config.json
RUN bun run test && bun run build

FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS source
WORKDIR /build
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=frontend /build/internal/web/static/app.js ./internal/web/static/app.js

FROM source AS test
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build go test -count=1 ./...
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build go vet ./... && go vet -tags=integration ./...

FROM test AS build
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags='-s -w' -o /out/marktplaats-monitor ./cmd/web     && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags='-s -w' -o /out/marktplaats-scraper ./cmd/scraper

FROM alpine:3.24 AS runtime
# Alpine's fixed packages land at every build, before a new base image
# has them (zlib 1.4-r0, #116).
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates && addgroup -S monitor && adduser -S -G monitor monitor \
    && mkdir -p /app/config
WORKDIR /app
# Two programs in one image: the web app (the default) and the scraper,
# which Compose runs with its own entrypoint.
COPY --from=build /out/marktplaats-monitor /usr/local/bin/marktplaats-monitor
COPY --from=build /out/marktplaats-scraper /usr/local/bin/marktplaats-scraper
COPY config/config.json /app/config/config.json
USER monitor
ENV APP_CONFIG=/app/config/config.json APP_ADDR=0.0.0.0:8080
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["marktplaats-monitor", "healthcheck"]
ENTRYPOINT ["marktplaats-monitor"]
CMD ["serve"]
