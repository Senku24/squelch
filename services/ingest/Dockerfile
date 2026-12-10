# Build from the repository root: docker build -f services/ingest/Dockerfile .
FROM golang:1.27.5-alpine3.25 AS build
RUN apk add --no-cache build-base opus-dev pkgconf
WORKDIR /src
COPY packages/edgekit/ packages/edgekit/
COPY services/ingest/ services/ingest/
WORKDIR /src/services/ingest
ARG VERSION=dev
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ingest ./cmd/ingest

FROM alpine:3.25
# libopus decodes frames for VAD segmentation.
RUN apk add --no-cache opus ca-certificates && adduser -D -u 10001 ingest
COPY --from=build /out/ingest /usr/local/bin/ingest
USER ingest
EXPOSE 7443 8090 9111
ENTRYPOINT ["ingest"]
