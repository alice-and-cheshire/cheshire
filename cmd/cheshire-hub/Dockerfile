# syntax=docker/dockerfile:1
# make image SVC=cheshire-hub — the server side: station sessions, the turn.
# Pure Go without cgo (design §1: "the hub is written in pure Go without cgo").
#
# Spotify: Soloist (the official headless client) + headless PulseAudio.
# Soloist outputs only through PipeWire/PulseAudio (docs/spotify.md):
# pulse gives a pipe-sink into a FIFO, the hub reads the FIFO and streams PCM to the speakers.
#
# Debian trixie: Soloist needs glibc >= 2.38 (bookworm has 2.36, not enough);
# the binary does not link libpulse (it implements the Pulse protocol itself).
# The Soloist binary is proprietary and lives in out/ (outside git); a build
# lives 90 days (docs/spotify.md). It is optional: without out/soloist the image
# still builds, and music in it is "not configured".
#
# State lives in /data/cheshire (CHESHIRE_DATA_DIR): SQLite and secret.key. The directory
# belongs to 65534, so a named compose volume created from the image is writable
# right away. Liveness check: cheshire-hub healthcheck (GET /healthz).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
# VERSION — the image tag (make image passes IMAGE_TAG): shown in the UI and as service.version of traces.
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /cheshire-hub ./cmd/cheshire-hub
# Soloist only if it is in out/: a COPY with a pattern that matches nothing is an error in
# Docker, so the choice is made here, in the build stage.
RUN mkdir -p /opt/soloist && if [ -f out/soloist ]; then cp out/soloist /opt/soloist/soloist; fi

FROM debian:trixie-slim
RUN apt-get update -qq && apt-get install -y --no-install-recommends \
    pulseaudio ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=build /cheshire-hub /cheshire-hub
COPY --from=build /opt/soloist/ /usr/local/bin/
RUN mkdir -p /data/cheshire && chown 65534:65534 /data/cheshire && chmod 0700 /data/cheshire
EXPOSE 9090
USER 65534:65534
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 CMD ["/cheshire-hub", "healthcheck"]
ENTRYPOINT ["/cheshire-hub"]
