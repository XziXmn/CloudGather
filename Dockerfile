# Stage 1: Build embedded React/Vite frontend on native build host
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: Cross-compile pure-Go zero-CGO single binary with embedded dist
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
ARG VERSION=v0.1.0
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -ldflags="-s -w -X github.com/XziXmn/CloudGather/v2/internal/api.AppVersion=${VERSION} -X github.com/XziXmn/CloudGather/v2/internal/mcp.DefaultServerVersion=${VERSION}" -o /out/cirro ./cmd/cirro

# Stage 3: Minimal runtime image with ffmpeg & su-exec for legacy /data ownership compatibility
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata ffmpeg su-exec \
  && addgroup -g 1000 -S cirro && adduser -u 1000 -S -G cirro cirro \
  && mkdir -p /data && chown -R 1000:1000 /data
COPY --from=go-builder /out/cirro /usr/local/bin/cirro
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod 0755 /usr/local/bin/docker-entrypoint.sh

ENV TZ=Asia/Shanghai \
    PUID=1000 \
    PGID=1000 \
    CIRRO_ADDR=0.0.0.0:8086 \
    CIRRO_DATA=/data

VOLUME ["/data"]
EXPOSE 8086 8097

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["sh", "-c", "if [ \"$(id -u)\" = \"0\" ]; then exec su-exec \"${PUID:-1000}:${PGID:-1000}\" /usr/local/bin/cirro healthcheck; else exec /usr/local/bin/cirro healthcheck; fi"]

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["serve"]
