#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Daemon checks: formatting, vet, staticcheck, race-enabled tests, the big
# tests without -race and cross-compilation for every release target.
set -eu
cd "$(dirname "$0")/../../daemon"

echo "== gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
    echo "These files need gofmt:"
    echo "$unformatted"
    exit 1
fi

echo "== go vet"
go vet ./...

echo "== staticcheck"
go run honnef.co/go/tools/cmd/staticcheck@latest ./...

echo "== go test -race"
CGO_ENABLED=1 go test -race -count=1 ./...

# Too slow under -race, where they skip themselves.
echo "== go test (big tests, no -race)"
go test -count=1 -run 'BigLists' ./internal/daemon

echo "== cross-compile"
for target in linux/amd64 linux/arm64 linux/arm windows/amd64; do
    echo "   $target"
    GOOS=${target%/*} GOARCH=${target#*/} GOARM=7 CGO_ENABLED=0 go build ./...
done
