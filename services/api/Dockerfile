# Build from the repository root: docker build -f services/api/Dockerfile .
FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY packages/contracts/go/ packages/contracts/go/
COPY packages/edgekit/ packages/edgekit/
COPY services/api/ services/api/
WORKDIR /src/services/api
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/api ./cmd/api

FROM alpine:3.25
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 api
COPY --from=build /out/api /usr/local/bin/api
USER api
EXPOSE 8080 9113
ENTRYPOINT ["api"]
