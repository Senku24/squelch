# Build from the repository root: docker build -f services/api/Dockerfile .
# Targets: api (default, last stage), clipworker (adds ffmpeg + fonts).
FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY packages/contracts/go/ packages/contracts/go/
COPY packages/edgekit/ packages/edgekit/
COPY services/api/ services/api/
WORKDIR /src/services/api
ARG VERSION=dev
RUN for c in api clipworker retention contentload blockaudit; do \
      CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/$c ./cmd/$c || exit 1; \
    done

# Clip renderer: ffmpeg (with libass for captions) and the caption font.
FROM alpine:3.25 AS clipworker
RUN apk add --no-cache ca-certificates ffmpeg font-dejavu && adduser -D -u 10001 api
COPY --from=build /out/clipworker /usr/local/bin/clipworker
ENV CLIP_FONTS_DIR=/usr/share/fonts/dejavu
USER api
EXPOSE 9114
ENTRYPOINT ["clipworker"]

FROM alpine:3.25 AS api
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 api
COPY --from=build /out/api /out/retention /out/contentload /out/blockaudit /usr/local/bin/
COPY content/ /srv/content/
COPY data/telephony.csv /srv/data/telephony.csv
USER api
EXPOSE 8080 9113
ENTRYPOINT ["api"]
