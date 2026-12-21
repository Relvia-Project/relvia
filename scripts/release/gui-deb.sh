#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Builds the relvia-gui .deb against the system Qt. Run on the Debian or
# Ubuntu release it is for (Qt 6.8 or newer), e.g. in Docker:
#
#   docker run --rm -v "$PWD:/src" -w /src debian:trixie \
#       sh scripts/release/gui-deb.sh 1.2.3
#
# Output goes to packaging/out/.
set -eu
VERSION=${1:?usage: gui-deb.sh VERSION}
root=$(cd "$(dirname "$0")/../.." && pwd)
out="$root/packaging/out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends cmake ninja-build g++ qt6-base-dev \
    dpkg-dev golang-go ca-certificates >/dev/null

cmake -S "$root/gui" -B "$work/build" -G Ninja -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX=/usr -DRELVIA_BUILD_TESTS=OFF -DRELVIA_VERSION="$VERSION"
cmake --build "$work/build"
DESTDIR="$work/stage" cmake --install "$work/build" --strip

# Library dependencies, as Debian names them on this release.
mkdir -p "$work/shlib/debian"
printf 'Source: relvia\n\nPackage: relvia-gui\nArchitecture: any\n' >"$work/shlib/debian/control"
deps=$(cd "$work/shlib" && dpkg-shlibdeps -O "$work/stage/usr/bin/relvia-gui" 2>/dev/null |
    sed -n 's/^shlibs:Depends=//p')
arch=$(dpkg --print-architecture)

{
    cat <<YAML
name: relvia-gui
arch: $arch
platform: linux
version: $VERSION
section: net
priority: optional
maintainer: DrakiaXYZ <565558+TheDgtl@users.noreply.github.com>
homepage: https://github.com/Relvia-Project/relvia
license: GPL-3.0-or-later
description: |
  Friend-to-friend file sharing: the desktop app
  Relvia shares folders with a small group of friends over encrypted
  connections. This is the desktop app. It controls the Relvia daemon
  (package relvia-daemon) on this computer, or one on a NAS or server.
recommends:
  - relvia-daemon
YAML
    echo "depends:"
    echo "$deps" | tr ',' '\n' | sed 's/^ *//; /^$/d; s/^/  - /'
    echo "  - qt6-qpa-plugins"
    echo "contents:"
    (cd "$work/stage" && find . -type f | sort) | while read -r f; do
        mode=0644
        case "$f" in ./usr/bin/*) mode=0755 ;; esac
        printf '  - src: %s\n    dst: %s\n    file_info: {mode: %s}\n' "$work/stage/${f#./}" "/${f#./}" "$mode"
    done
    printf '  - src: %s\n    dst: /usr/share/doc/relvia-gui/copyright\n    file_info: {mode: 0644}\n' "$root/LICENSE"
} >"$work/nfpm.yaml"

mkdir -p "$out"
(cd "$work" && go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.43.1 package \
    --config "$work/nfpm.yaml" --packager deb --target "$out/")
