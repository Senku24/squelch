# Build from the repository root: docker build -f services/fusion/Dockerfile .
FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY packages/contracts/go/ packages/contracts/go/
COPY services/fusion/ services/fusion/
WORKDIR /src/services/fusion
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/fusion ./cmd/fusion

FROM alpine:3.25
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 fusion
COPY --from=build /out/fusion /usr/local/bin/fusion
USER fusion
EXPOSE 9114
ENTRYPOINT ["fusion"]
