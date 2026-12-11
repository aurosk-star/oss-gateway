# syntax=docker/dockerfile:1

FROM golang:1.26.12-alpine AS api-build
WORKDIR /src
RUN apk add --no-cache gcc g++ musl-dev
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/api ./cmd/api
COPY ent ./ent
COPY internal ./internal
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -trimpath -ldflags "-X oneimg/internal/platform/config.Version=${VERSION}" -o /out/oss-gateway-api ./cmd/api

FROM alpine:3.23 AS api
RUN apk add --no-cache ca-certificates libstdc++ tzdata && \
    addgroup -S app && adduser -S -G app app && \
    mkdir -p /data/uploads && chown app:app /data/uploads
COPY --from=api-build /out/oss-gateway-api /usr/local/bin/oss-gateway-api
WORKDIR /app
COPY LICENSE /usr/share/licenses/oss-gateway/apache-2.0.txt
COPY NOTICE /usr/share/licenses/oss-gateway/NOTICE
COPY LICENSES/ONEIMG-MIT.txt /usr/share/licenses/oss-gateway/oneimg-mit.txt
COPY internal/adapter/media/watermark/OFL-Noto-Sans-SC.txt /usr/share/licenses/oss-gateway/noto-sans-sc.txt
USER app
ENV HTTP_PORT=18473 LOCAL_STORAGE_ROOT=/data/uploads GIN_MODE=release
EXPOSE 18473
ENTRYPOINT ["oss-gateway-api"]

FROM oven/bun:1.4.5-slim AS web-deps
WORKDIR /app
COPY web/package.json web/bun.lock ./

FROM web-deps AS web-build
RUN --mount=type=cache,target=/root/.bun/install/cache bun install --frozen-lockfile
COPY web/src ./src
COPY web/tsconfig.json web/vite.config.ts ./
RUN bun run build

FROM web-deps AS web-prod-deps
RUN --mount=type=cache,target=/root/.bun/install/cache bun install --frozen-lockfile --production

FROM oven/bun:1.4.5-slim AS web
WORKDIR /app
COPY --from=web-prod-deps /app/node_modules ./node_modules
COPY --from=web-build /app/dist ./dist
COPY web/serve.ts ./serve.ts
COPY LICENSE NOTICE LICENSES/ONEIMG-MIT.txt /usr/share/licenses/oss-gateway/
COPY internal/adapter/media/watermark/OFL-Noto-Sans-SC.txt /usr/share/licenses/oss-gateway/noto-sans-sc.txt
USER bun
ENV NODE_ENV=production HOST=0.0.0.0 PORT=14327
EXPOSE 14327
ENTRYPOINT ["bun", "serve.ts"]
