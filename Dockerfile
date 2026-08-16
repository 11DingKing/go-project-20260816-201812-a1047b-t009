# syntax=docker/dockerfile:1

# Build stage: Go 1.26 toolchain (pinned, not latest), multi-arch aware.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# Runtime stage: minimal base, only the server binary is copied in.
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && mkdir -p /data
WORKDIR /app
COPY --from=builder /out/server /app/server
ENV ADDR=:50405 \
    SNAPSHOT_PATH=/data/state.json \
    RETRY_INTERVAL=3m \
    RETRY_MAX_ATTEMPTS=3
EXPOSE 50405
ENTRYPOINT ["/app/server"]
