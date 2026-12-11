# syntax=docker/dockerfile:1

# Build stage: static binary, no cgo, no model weights.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/voice-clone ./cmd/server

# Runtime stage: ffprobe for upload validation, unprivileged user, /data volume.
FROM alpine:3.22
RUN apk add --no-cache ffmpeg ca-certificates && adduser -D -u 10001 app
COPY --from=build /out/voice-clone /usr/local/bin/voice-clone
# The container runs as uid 10001, so /data must be owned by it before the
# volume is mounted: an empty named volume inherits the ownership of this path.
RUN mkdir -p /data && chown app:app /data
USER app
ENV VC_DATA_DIR=/data \
    VC_HTTP_ADDR=:8080 \
    VC_ENV=production
VOLUME ["/data"]
EXPOSE 8080
# /health/live needs no credentials, so it is safe to probe from inside.
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/health/live || exit 1
ENTRYPOINT ["/usr/local/bin/voice-clone"]
