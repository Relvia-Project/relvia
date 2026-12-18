#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Builds the daemon and the Qt GUI on Linux and runs the GUI tests, including
# the end-to-end test against the real daemon.
#
# Needs: Go, CMake, Ninja, a C++20 compiler and Qt 6.8+ (Debian 13:
# cmake ninja-build g++ qt6-base-dev).
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)

echo "== build relviad"
(cd "$root/daemon" && CGO_ENABLED=0 go build -o "$root/daemon/bin/" ./cmd/...)

echo "== build GUI"
cd "$root/gui"
cmake --preset debug
cmake --build --preset debug

echo "== GUI tests"
RELVIA_DAEMON="$root/daemon/bin/relviad" QT_QPA_PLATFORM=offscreen ctest --preset debug
