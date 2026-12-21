#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Builds Relvia-VERSION-x86_64.AppImage: the desktop app with Qt, plus the
# daemon, so one file runs everything. Built on Ubuntu 22.04 with Qt from
# the Qt online archive, so it runs on glibc 2.35 and newer:
#
#   docker run --rm -v "$PWD:/src" -w /src ubuntu:22.04 \
#       sh scripts/release/appimage.sh 1.2.3
#
# Output goes to packaging/out/.
set -eu
VERSION=${1:?usage: appimage.sh VERSION}
QT_VERSION=${QT_VERSION:-6.8.3}
# GO_VERSION: default the newest Go 1.26 release (go.mod needs 1.26.12 at least).
GO_VERSION=${GO_VERSION:-}
root=$(cd "$(dirname "$0")/../.." && pwd)
out="$root/packaging/out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends ca-certificates wget file g++ make cmake ninja-build \
    python3-pip libgl-dev libegl1 libxkbcommon-x11-0 libfontconfig1 libfreetype6 libdbus-1-3 \
    libxcb-cursor0 libxcb-icccm4 libxcb-image0 libxcb-keysyms1 libxcb-randr0 libxcb-render-util0 \
    libxcb-shape0 libxcb-xinerama0 libxcb-xkb1 libxcb-xfixes0 libx11-xcb1 libglib2.0-0 \
    libwayland-client0 libwayland-cursor0 libwayland-egl1 >/dev/null

# Qt and Go.
if [ -z "$GO_VERSION" ]; then
    GO_VERSION=$(wget -q -O- 'https://go.dev/dl/?mode=json&include=all' |
        grep -o '"version": *"go1\.26\.[0-9]*"' | grep -o '1\.26\.[0-9]*' | sort -t. -k3 -n | tail -1)
    [ -n "$GO_VERSION" ] || { echo "can't find the newest Go 1.26 release on go.dev" >&2; exit 1; }
fi
echo "Using Go $GO_VERSION"
pip3 install -q aqtinstall
(cd "$work" && aqt install-qt -O "$work/qt" linux desktop "$QT_VERSION" linux_gcc_64 >/dev/null)
qt="$work/qt/$QT_VERSION/gcc_64"
wget -q -O- "https://go.dev/dl/go$GO_VERSION.linux-amd64.tar.gz" | tar -C "$work" -xz
export PATH="$work/go/bin:$PATH"

# The daemon (static) and the GUI.
app="$work/AppDir"
mkdir -p "$app/usr/bin"
(cd "$root/daemon" && CGO_ENABLED=0 go build -trimpath -tags timetzdata \
    -ldflags "-s -w -X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Version=$VERSION -X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Packaging=appimage" \
    -o "$app/usr/bin/" ./cmd/relviad ./cmd/relvia)
cmake -S "$root/gui" -B "$work/build" -G Ninja -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_PREFIX_PATH="$qt" -DCMAKE_INSTALL_PREFIX=/usr -DRELVIA_BUILD_TESTS=OFF \
    -DRELVIA_VERSION="$VERSION"
cmake --build "$work/build"
DESTDIR="$app" cmake --install "$work/build" --strip

# Bundle Qt and its libraries, then pack.
cd "$work"
for tool in linuxdeploy-x86_64.AppImage linuxdeploy-plugin-qt-x86_64.AppImage; do
    repo=${tool%-x86_64.AppImage}
    wget -q "https://github.com/linuxdeploy/$repo/releases/download/continuous/$tool"
    chmod +x "$tool"
done
export APPIMAGE_EXTRACT_AND_RUN=1 QMAKE="$qt/bin/qmake" LD_LIBRARY_PATH="$qt/lib"
export LINUXDEPLOY_OUTPUT_VERSION="$VERSION"
./linuxdeploy-x86_64.AppImage --appdir "$app" --plugin qt \
    --desktop-file "$app/usr/share/applications/relvia.desktop" \
    --icon-file "$app/usr/share/icons/hicolor/256x256/apps/relvia.png"

# Licenses of everything bundled (packaging/README.md): ours, Go and its
# modules, Qt and what it contains (from Qt's SBOM), ICU (which comes with
# Qt), and the Debian copyright file of every library taken from the system.
doc="$app/usr/share/doc/relvia"
mkdir -p "$doc" "$work/qtfiles"
cp "$root/LICENSE" "$doc/"
(cd "$root/daemon" && go run ./tools/notices go -goos linux -goarch amd64 -tags timetzdata \
    -o "$doc/relviad-relvia.txt" ./cmd/relviad ./cmd/relvia)
for lib in "$app"/usr/lib/*.so*; do
    base=${lib##*/}
    if [ -e "$qt/lib/$base" ]; then
        touch "$work/qtfiles/$base" # only the names matter
        continue
    fi
    pkg=
    for dir in /lib/x86_64-linux-gnu /usr/lib/x86_64-linux-gnu; do
        pkg=$(dpkg -S "$dir/$base" 2>/dev/null | head -1 | cut -d: -f1) && [ -n "$pkg" ] && break
    done
    [ -n "$pkg" ] || { echo "$base comes from neither Qt nor a Debian package: add its license" >&2; exit 1; }
    [ -f "/usr/share/doc/$pkg/copyright" ] || { echo "$pkg has no copyright file" >&2; exit 1; }
    mkdir -p "$app/usr/share/doc/$pkg"
    cp -L "/usr/share/doc/$pkg/copyright" "$app/usr/share/doc/$pkg/copyright"
done
(cd "$root/daemon" && go run ./tools/notices qt -sbom "$qt/sbom" -texts "$root/packaging/licenses/spdx" \
    -ignore 'libicu*' -o "$doc/qt.txt" "$work/qtfiles" "$app/usr/plugins")
icu=$(ls "$work/qtfiles" | sed -n 's/^libicuuc\.so\.\([0-9][0-9]*\)$/\1/p')
if [ -n "$icu" ]; then
    set -- "$root"/packaging/licenses/ICU-"$icu".*.txt
    [ -f "$1" ] || { echo "Qt ships ICU $icu: add its LICENSE as packaging/licenses/ICU-$icu.x.txt" >&2; exit 1; }
    cp "$1" "$doc/ICU.txt"
fi
chmod 644 "$doc"/*

./linuxdeploy-x86_64.AppImage --appdir "$app" --output appimage
mkdir -p "$out"
mv Relvia-*.AppImage "$out/"
ls -l "$out"/Relvia-*.AppImage
