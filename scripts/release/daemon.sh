#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Release builds of the daemon and CLI: static tarballs for Linux (amd64,
# arm64, armv7), a zip for Windows, and relvia-daemon .deb and .rpm
# packages. Output goes to packaging/out/.
#
#   scripts/release/daemon.sh 1.2.3
set -eu
VERSION=${1:?usage: daemon.sh VERSION}
root=$(cd "$(dirname "$0")/../.." && pwd)
dist="$root/packaging/out"
mkdir -p "$dist"
NFPM="go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.43.1"
buildinfo=git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo

# PACKAGING says how the build is installed (buildinfo.Packaging), so its
# update notice can say how to update.
build() { # GOOS GOARCH GOARM OUT PACKAGING
    echo "== $1/$2${3:+v$3} ($5)"
    (cd "$root/daemon" && GOOS=$1 GOARCH=$2 GOARM=$3 CGO_ENABLED=0 \
        go build -trimpath -tags timetzdata \
            -ldflags "-s -w -X $buildinfo.Version=$VERSION -X $buildinfo.Packaging=$5" \
            -o "$4/" ./cmd/relviad ./cmd/relvia)
}

# The licenses of Go and of the modules linked into that build.
notices() { # GOOS GOARCH FILE
    (cd "$root/daemon" && go run ./tools/notices go -goos "$1" -goarch "$2" -tags timetzdata \
        -o "$3" ./cmd/relviad ./cmd/relvia)
}

for t in amd64: arm64: arm:7; do
    arch=${t%%:*}
    arm=${t#*:}
    name=relvia-daemon_${VERSION}_linux_${arch}${arm:+v$arm}
    stage="$dist/stage/$name"
    rm -rf "$stage"
    mkdir -p "$stage/systemd"
    build linux "$arch" "$arm" "$stage" archive
    notices linux "$arch" "$stage/THIRD-PARTY-NOTICES.txt"
    cp "$root/LICENSE" "$root/docs/headless.md" "$stage/"
    cp "$root/packaging/systemd/user/relviad.service" "$stage/systemd/relviad.user.service"
    cp "$root/packaging/systemd/system/relviad.service" "$stage/systemd/relviad.system.service"
    cp "$root/packaging/systemd/relvia.sysusers" "$stage/systemd/"
    tar -C "$dist/stage" -czf "$dist/$name.tar.gz" "$name"

    # The packages get a build of their own, which says it's a package.
    pkgbin="$dist/stage/pkg-$arch$arm"
    rm -rf "$pkgbin"
    build linux "$arch" "$arm" "$pkgbin" package
    cp "$stage/THIRD-PARTY-NOTICES.txt" "$pkgbin/"
    # nfpm expands variables in some fields only: fill in the paths here.
    sed "s#\${BIN}#$pkgbin#g" "$root/packaging/linux/relvia-daemon.nfpm.yaml" >"$dist/stage/nfpm.yaml"
    for fmt in deb rpm; do
        # arm7 makes nfpm say armhf (.deb) and armv7hl (.rpm).
        (cd "$root" && VERSION=$VERSION ARCH=$arch$arm \
            $NFPM package --config "$dist/stage/nfpm.yaml" --packager "$fmt" --target "$dist/")
    done
done

name=relvia-daemon_${VERSION}_windows_amd64
stage="$dist/stage/$name"
rm -rf "$stage"
mkdir -p "$stage"
build windows amd64 "" "$stage" archive
notices windows amd64 "$stage/THIRD-PARTY-NOTICES.txt"
cp "$root/LICENSE" "$root/docs/headless.md" "$stage/"
(cd "$dist/stage" && rm -f "$dist/$name.zip" && \
    if command -v zip >/dev/null; then zip -qr "$dist/$name.zip" "$name"; \
    else tar -a -cf "$dist/$name.zip" "$name"; fi)

rm -rf "$dist/stage"
ls -l "$dist"
