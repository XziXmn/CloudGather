# Stage 1: Build embedded React/Vite frontend
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: Build pure-Go zero-CGO single binary with embedded dist
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/cirro ./cmd/cirro

# Stage 3: Minimal runtime image with ffmpeg for optional cover extraction
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata ffmpeg
COPY --from=go-builder /out/cirro /usr/local/bin/cirro

ENV TZ=Asia/Shanghai \
    CIRRO_ADDR=0.0.0.0:8086 \
    CIRRO_DATA=/data

VOLUME ["/data"]
EXPOSE 8086 8097

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD ["/usr/local/bin/cirro", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/cirro"]
CMD ["serve"]
