# SPDX-License-Identifier: GPL-3.0-or-later
# The Relvia daemon for NAS and server installs. Build from the repository
# root, for one platform or several:
#
#   docker build --pull -f packaging/docker/Dockerfile -t relvia .
#   docker buildx build --pull -f packaging/docker/Dockerfile \
#       --platform linux/amd64,linux/arm64,linux/arm/v7 -t relvia .
#
# --pull fetches the newest Go 1.26 image; go.mod needs 1.26.12 at least, and
# an older cached image fails the build.
#
# See docs/headless.md for running it.

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
ARG VERSION=0.0.0-dev
WORKDIR /src
COPY daemon/go.mod daemon/go.sum ./
RUN go mod download
COPY daemon/ ./
# timetzdata: the speed limit schedule follows local time (set TZ).
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} CGO_ENABLED=0 \
    go build -trimpath -tags timetzdata \
        -ldflags "-s -w -X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Version=$VERSION -X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Packaging=docker" \
        -o /out/usr/bin/ ./cmd/relviad ./cmd/relvia \
 && mkdir -p /out/config /out/downloads \
 && chown 1000:1000 /out/config /out/downloads
# The license, and those of Go and of the modules in this build.
COPY LICENSE /out/usr/share/doc/relvia/
RUN go run ./tools/notices go -goos $TARGETOS -goarch $TARGETARCH -tags timetzdata \
        -o /out/usr/share/doc/relvia/THIRD-PARTY-NOTICES.txt ./cmd/relviad ./cmd/relvia

FROM scratch
COPY --from=build /out/ /
# Everything the daemon keeps (identity, database, logs) is in /config;
# downloads go to /downloads until another folder is chosen. Mount the
# folders to share anywhere (e.g. /shares/music).
ENV RELVIA_HOME=/config \
    RELVIA_DOWNLOAD_DIR=/downloads \
    RELVIA_REMOTE_LISTEN=:47531 \
    HOME=/config
VOLUME ["/config", "/downloads"]
# 47530/udp: friends. 47531/tcp: remote control by the Relvia app.
EXPOSE 47530/udp 47531/tcp
USER 1000:1000
HEALTHCHECK --interval=1m --timeout=10s CMD ["/usr/bin/relvia", "status"]
ENTRYPOINT ["/usr/bin/relviad"]

LABEL org.opencontainers.image.title="Relvia daemon" \
      org.opencontainers.image.description="Friend-to-friend file sharing: the headless daemon" \
      org.opencontainers.image.licenses="GPL-3.0-or-later" \
      org.opencontainers.image.source="https://github.com/Relvia-Project/relvia"
