#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# macOS CI: daemon tests, then GUI build and tests.
#
# Needs: Go, Xcode's command line tools, CMake, Ninja and Qt 6.8+.
# Environment (the GitHub workflow sets it after installing Qt):
#   QT_DIR  Qt kit, e.g. ~/Qt/6.8.3/macos
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
: "${QT_DIR:?QT_DIR must be set to the Qt kit}"

# macOS allows 103 characters in a socket's path, and its own temporary
# folder already takes 49 of them: tests would run out.
TMPDIR=$(mktemp -d /tmp/relvia.XXXXXX)
export TMPDIR
trap 'rm -rf "$TMPDIR"' EXIT

# The folder watcher needs cgo (FSEvents).
export CGO_ENABLED=1

echo "== daemon tests"
cd "$root/daemon"
go version
go vet ./...
# -short as on Windows: the Linux job runs the big and speed-bound tests.
go test -race -short -count=1 ./...
go build -o bin/ ./cmd/...

echo "== GUI build"
cd "$root/gui"
cmake --preset debug "-DCMAKE_PREFIX_PATH=$QT_DIR"
cmake --build --preset debug

echo "== GUI tests"
RELVIA_DAEMON="$root/daemon/bin/relviad" ctest --preset debug
