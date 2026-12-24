#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Runs every fuzz target for FUZZTIME each (default 30s): the parsers that
# read what friends, the network and remote controllers send. A failure
# leaves the crashing input in that package's testdata/fuzz folder, where
# go test then replays it.
#
# FUZZ_SHARD=2/3 runs only the second third of them: CI runs the parts side
# by side.
set -eu
cd "$(dirname "$0")/../../daemon"
FUZZTIME=${FUZZTIME:-30s}
FUZZ_SHARD=${FUZZ_SHARD:-1/1}
shard=${FUZZ_SHARD%/*}
shards=${FUZZ_SHARD#*/}
if ! [ "$shard" -ge 1 ] || ! [ "$shard" -le "$shards" ]; then
    echo "FUZZ_SHARD must be like 2/3, not $FUZZ_SHARD" >&2
    exit 2
fi

# "package target" lines, found in the source: go test -list would compile
# every package first. Sorted, so each shard sees the same list and gets
# neighbours, which share a package and so its compilation.
targets=$(grep -rE --include='*_test.go' '^func Fuzz[A-Za-z0-9_]*\(' . |
    sed 's#/[^/]*_test\.go:func \(Fuzz[A-Za-z0-9_]*\)(.*# \1#' | LC_ALL=C sort)
[ -n "$targets" ] || { echo "found no fuzz targets" >&2; exit 1; }
total=$(printf '%s\n' "$targets" | wc -l)

n=0
for word in $targets; do
    case $word in ./*) pkg=$word; continue ;; esac
    if [ $((n * shards / total + 1)) -eq "$shard" ]; then
        echo "== $word ($pkg)"
        go test "$pkg" -run '^$' -fuzz "^$word\$" -fuzztime "$FUZZTIME"
    fi
    n=$((n + 1))
done
