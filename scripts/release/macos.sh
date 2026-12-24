#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Builds Relvia-VERSION-arm64.dmg, the macOS disk image: Relvia.app with
# Qt, the daemon and the CLI, for Apple silicon and macOS 12 or newer.
#
#   QT_DIR=~/Qt/6.8.3/macos scripts/release/macos.sh 1.2.3
#
# Needs a Mac with Apple silicon, Go, Xcode's command line tools (with a
# macOS SDK older than 26 for Qt 6.8.3), CMake, Ninja and Qt 6.8+.
# Output goes to packaging/out/.
#
# The app isn't signed with an Apple developer certificate, only "ad hoc":
# that names no one, but Apple silicon runs nothing without a signature.
set -eu
VERSION=${1:?usage: macos.sh VERSION}
: "${QT_DIR:?QT_DIR must be set to the Qt kit}"
[ "$(uname -sm)" = "Darwin arm64" ] || { echo "macos.sh needs a Mac with Apple silicon" >&2; exit 1; }
root=$(cd "$(dirname "$0")/../.." && pwd)
out="$root/packaging/out"
dmg="$out/Relvia-$VERSION-arm64.dmg"
# In /tmp: the test below makes a socket here, whose path can't be long.
# With its real path, as /tmp is a symlink to /private/tmp: Qt's moc writes
# relative #includes, which lead elsewhere from a path with a symlink in it.
work=$(cd "$(mktemp -d /tmp/relvia.XXXXXX)" && pwd -P)
daemon=
mounted=
cleanup() {
    if [ -n "$daemon" ]; then
        kill "$daemon" 2>/dev/null || true
        wait "$daemon" 2>/dev/null || true # it still writes to $work
    fi
    if [ -n "$mounted" ]; then hdiutil detach -quiet -force "$work/mnt" || true; fi
    rm -rf "$work"
}
trap cleanup EXIT

# For the C compiler, CMake and the linker alike. As Qt 6.8 and Go 1.26, and
# LSMinimumSystemVersion in packaging/macos/Info.plist.in.
export MACOSX_DEPLOYMENT_TARGET=12.0

echo "== GUI"
cmake -S "$root/gui" -B "$work/build" -G Ninja -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_PREFIX_PATH="$QT_DIR" -DCMAKE_OSX_ARCHITECTURES=arm64 \
    -DRELVIA_BUILD_TESTS=OFF -DRELVIA_VERSION="$VERSION"
cmake --build "$work/build"
mkdir "$work/dmg"
app="$work/dmg/Relvia.app"
ditto "$work/build/relvia-gui.app" "$app"
"$QT_DIR/bin/macdeployqt" "$app"

echo "== daemon"
buildinfo=git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo
# With cgo, for the folder watcher (FSEvents).
(cd "$root/daemon" && CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
    go build -trimpath -tags timetzdata \
        -ldflags "-s -w -X $buildinfo.Version=$VERSION -X $buildinfo.Packaging=dmg" \
        -o "$app/Contents/MacOS/" ./cmd/relviad ./cmd/relvia)

echo "== third-party licenses"
licenses="$app/Contents/Resources/licenses"
mkdir -p "$licenses"
cp "$root/LICENSE" "$licenses/LICENSE.txt"
(cd "$root/daemon" &&
    go run ./tools/notices go -goos darwin -goarch arm64 -tags timetzdata \
        -o "$licenses/relviad-relvia.txt" ./cmd/relviad ./cmd/relvia &&
    go run ./tools/notices qt -sbom "$QT_DIR/sbom" -texts "$root/packaging/licenses/spdx" \
        -o "$licenses/qt.txt" "$app/Contents/Frameworks" "$app/Contents/PlugIns")

echo "== signature"
# Last, as any change to the app breaks it.
xattr -cr "$app"
codesign --force --deep --sign - "$app"
codesign --verify --deep --strict --verbose=2 "$app"

echo "== disk image"
ln -s /Applications "$work/dmg/Applications"
mkdir -p "$out"
# hdiutil fails now and then with "Resource busy" when something (Spotlight,
# usually) looks into the image while it's being made.
try=1
until hdiutil create -volname "Relvia $VERSION" -srcfolder "$work/dmg" -fs HFS+ -format UDZO -ov "$dmg"; do
    [ "$try" -lt 5 ] || exit 1
    try=$((try + 1))
    sleep 5
done

echo "== test"
# install-qt-action sets these, and they come before the app's own plugins.
unset QT_PLUGIN_PATH QT_QPA_PLATFORM_PLUGIN_PATH
mkdir "$work/mnt" "$work/home"
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$work/mnt" "$dmg"
mounted=1
bin="$work/mnt/Relvia.app/Contents/MacOS"
codesign --verify --deep --strict "$work/mnt/Relvia.app"
# The app starts, and loads nothing from this computer's own Qt or Homebrew:
# macdeployqt reports success even when it left something out.
DYLD_PRINT_LIBRARIES=1 "$bin/relvia-gui" --version >"$work/version.txt" 2>"$work/loaded.txt"
grep -F "$VERSION" "$work/version.txt"
for lib in Frameworks/QtCore.framework PlugIns/platforms/libqcocoa.dylib; do
    grep -qF "Relvia.app/Contents/$lib" "$work/loaded.txt" ||
        { echo "the app didn't load the $lib inside it:" >&2; cat "$work/loaded.txt" >&2; exit 1; }
done
qt=$(cd "$QT_DIR" && pwd -P)
if grep -F -e "$QT_DIR/" -e "$qt/" -e /opt/homebrew/ -e /usr/local/ "$work/loaded.txt"; then
    echo "the app uses libraries from outside it (above)" >&2
    exit 1
fi
# The daemon runs, and the CLI reaches it.
"$bin/relviad" --quiet --home "$work/home" --peer-listen 127.0.0.1:0 &
daemon=$!
try=1
until "$bin/relvia" --home "$work/home" status; do
    [ "$try" -lt 20 ] || { echo "the daemon doesn't answer" >&2; exit 1; }
    try=$((try + 1))
    sleep 0.5
done
ls -l "$dmg"
