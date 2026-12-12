# Build from the repository root: docker build -f services/relay/Dockerfile .
FROM golang:1.27.5-alpine3.25 AS build
# cgo + libopus: the silence packet and the AAC fallback decode Opus.
RUN apk add --no-cache build-base pkgconf opus-dev
WORKDIR /src
COPY packages/edgekit/ packages/edgekit/
COPY services/relay/go.mod services/relay/go.sum services/relay/
WORKDIR /src/services/relay
RUN go mod download
COPY services/relay/ ./
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/relay ./cmd/relay

FROM alpine:3.25
# opus: runtime libopus. ffmpeg: AAC-LC fallback encoder (RELAY_FFMPEG=off disables it).
RUN apk add --no-cache opus ffmpeg ca-certificates && adduser -D -u 10001 relay
COPY --from=build /out/relay /usr/local/bin/relay
USER relay
ENV RELAY_ADDR=:8088 RELAY_METRICS_ADDR=:9112
EXPOSE 8088 9112
HEALTHCHECK --interval=10s --timeout=2s CMD wget -qO- http://127.0.0.1:9112/healthz || exit 1
ENTRYPOINT ["relay"]
