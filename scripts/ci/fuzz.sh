#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Runs every fuzz target for FUZZTIME each (default 30s): the parsers that
# read what friends, the network and remote controllers send. A failure
# leaves the crashing input in that package's testdata/fuzz folder, where
# go test then replays it.
set -eu
cd "$(dirname "$0")/../../daemon"
FUZZTIME=${FUZZTIME:-30s}
for pkg in $(go list ./...); do
    for target in $(go test -list '^Fuzz' "$pkg" | grep '^Fuzz' || true); do
        echo "== $target ($pkg)"
        go test "$pkg" -run '^$' -fuzz "^$target\$" -fuzztime "$FUZZTIME"
    done
done
