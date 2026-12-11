# Build from the repository root: docker build -f services/notifier/Dockerfile .
FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY packages/contracts/go/ packages/contracts/go/
COPY services/notifier/ services/notifier/
WORKDIR /src/services/notifier
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/notifier ./cmd/notifier

FROM alpine:3.25
# tzdata: quiet hours and the daily cap use each user's IANA zone.
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 notifier
COPY --from=build /out/notifier /usr/local/bin/notifier
USER notifier
EXPOSE 9117
ENTRYPOINT ["notifier"]
