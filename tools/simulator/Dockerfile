# Build from the repository root: docker build -f tools/simulator/Dockerfile .
FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY packages/edgekit/ packages/edgekit/
COPY tools/simulator/ tools/simulator/
WORKDIR /src/tools/simulator
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/simulator .

FROM alpine:3.25
# ffmpeg (libopus) encodes audio; espeak-ng is the speech engine inside containers.
RUN apk add --no-cache ffmpeg espeak-ng ca-certificates && adduser -D -u 10001 sim \
    && mkdir -p /home/sim/cache && chown sim:sim /home/sim/cache
COPY --from=build /out/simulator /usr/local/bin/simulator
COPY tools/simulator/scenarios /scenarios
USER sim
WORKDIR /home/sim
ENV SQUELCH_SIM_TTS=espeak-ng SQUELCH_SIM_CACHE=/home/sim/cache
ENTRYPOINT ["simulator"]
