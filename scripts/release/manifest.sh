#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Writes the update manifest for a release, packaging/out/v1.json, which is
# served as https://relvia.drakai.xyz/update/v1.json (PLAN.md Phase 7b).
# Publish it only after the release and all its files are up: daemons that
# read it tell their users to go and get them.
#
#   scripts/release/manifest.sh 1.2.3            # an ordinary release
#   scripts/release/manifest.sh 1.2.3 security   # one that fixes a security problem
#
# RELEASED (YYYY-MM-DD) overrides the release date, which is today (UTC).
set -eu
VERSION=${1:?usage: manifest.sh VERSION [security]}
SECURITY=false
case ${2:-} in
"") ;;
security) SECURITY=true ;;
*) echo "manifest.sh: the second argument can only be \"security\"" >&2; exit 2 ;;
esac
# Daemons accept only MAJOR.MINOR.PATCH (no leading zeros, no suffix), and
# never offer anything else.
if ! printf '%s\n' "$VERSION" | grep -Eq '^(0|[1-9][0-9]{0,6})\.(0|[1-9][0-9]{0,6})\.(0|[1-9][0-9]{0,6})$'; then
    echo "manifest.sh: $VERSION isn't a release version (MAJOR.MINOR.PATCH)" >&2
    exit 2
fi
RELEASED=${RELEASED:-$(date -u +%Y-%m-%d)}
if ! printf '%s\n' "$RELEASED" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'; then
    echo "manifest.sh: RELEASED must be YYYY-MM-DD" >&2
    exit 2
fi
root=$(cd "$(dirname "$0")/../.." && pwd)
mkdir -p "$root/packaging/out"
# url is relative to the manifest: the site's /releases/VERSION page,
# which redirects to wherever the release is hosted.
printf '{"version":"%s","released":"%s","url":"/releases/%s","security":%s}\n' \
    "$VERSION" "$RELEASED" "$VERSION" "$SECURITY" >"$root/packaging/out/v1.json"
cat "$root/packaging/out/v1.json"
