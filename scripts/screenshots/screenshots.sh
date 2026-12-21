#!/bin/bash
# SPDX-License-Identifier: GPL-3.0-or-later
# Re-creates the website's screenshots of the GUI: five real daemons on
# loopback (Alex and four friends) with fixed identities and fake shared
# files, then the real main window, connected to Alex's daemon, rendered in
# light and dark. See README.md in this folder.
#
# Usage: scripts/screenshots/screenshots.sh [OUT_DIR]
#   OUT_DIR  where the six PNGs go (default: website/img)
# Environment:
#   QT_DIR      Qt prefix, e.g. C:/Qt/6.12.0/mingw_64 (when CMake can't find Qt)
#   WORK        work folder (default: $TMPDIR/relvia-screenshots); needs ~9 GB
#   VERSION     daemon version in the status bar (default: the latest tag)
#   BASE_PORT   first of five loopback UDP ports (default 47611)
#   KEEP=1      leave the daemons running afterwards
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OUT=${1:-$ROOT/website/img}
WORK=${WORK:-${TMPDIR:-/tmp}/relvia-screenshots}
BASE_PORT=${BASE_PORT:-47611}
VERSION=${VERSION:-$(git -C "$ROOT" describe --tags --abbrev=0 2>/dev/null | sed 's/^v//')}
VERSION=${VERSION:-0.0.0}
FRIENDS=(sam priya jonas mei)
ALL=(alex "${FRIENDS[@]}")
declare -A NAME=([alex]=Alex [sam]=Sam [priya]=Priya [jonas]=Jonas [mei]=Mei)

case "$(uname -s)" in
MINGW* | MSYS* | CYGWIN*)
    WINDOWS=1
    EXE=.exe
    native() { cygpath -m "$1"; }
    ;;
*)
    WINDOWS=
    EXE=
    native() { printf '%s\n' "$1"; }
    ;;
esac
if [ -n "${QT_DIR:-}" ]; then
    # PATH needs /c/... in Git Bash: the colon in C:/... would split it.
    if [ -n "$WINDOWS" ]; then export PATH="$(cygpath -u "$QT_DIR")/bin:$PATH"; else export PATH="$QT_DIR/bin:$PATH"; fi
    export CMAKE_PREFIX_PATH="$QT_DIR${CMAKE_PREFIX_PATH:+;$CMAKE_PREFIX_PATH}"
fi

step() { printf '\n== %s\n' "$*"; }
die() {
    printf 'screenshots.sh: %s\n' "$*" >&2
    exit 1
}

# wait_for SECONDS WHAT COMMAND...: runs COMMAND until it succeeds.
wait_for() {
    local secs=$1 what=$2
    shift 2
    for _ in $(seq $((secs * 2))); do
        "$@" >/dev/null 2>&1 && return 0
        sleep 0.5
    done
    die "timed out waiting for $what"
}

RUN="$WORK/run"
BIN="$WORK/bin"
[ -n "$WORK" ] && [ "$WORK" != / ] || die "bad WORK folder"

endpoint() {
    if [ -n "$WINDOWS" ]; then echo "relvia-screenshots-$1"; else native "$RUN/home/$1/control.sock"; fi
}
port() {
    local i
    for i in "${!ALL[@]}"; do
        if [ "${ALL[$i]}" = "$1" ]; then echo $((BASE_PORT + i)); fi
    done
}
r() {
    local who=$1
    shift
    "$BIN/relvia$EXE" -home "$(native "$RUN/home/$who")" -endpoint "$(endpoint "$who")" "$@"
}
fingerprint() { r "$1" id | sed -n 's/^Fingerprint: *//p'; }
# alex_has WORDS ARGS...: whether one line of `relvia ARGS` on Alex's daemon
# matches every word of WORDS (each an extended regular expression).
alex_has() {
    local out word
    out=$(r alex "${@:2}") || return 1
    for word in $1; do out=$(grep -E -- "$word" <<<"$out") || return 1; done
}
# percent NAME: how far Alex's download of NAME is, without the %.
percent() {
    local out
    out=$(r alex downloads) || return 1
    out=$(grep -F -- "$1" <<<"$out") || return 1
    grep -o '[0-9]*%' <<<"$out" | head -1 | tr -d %
}

PIDS=()
cleanup() {
    if [ "${KEEP:-}" = 1 ]; then
        printf '\nKEEP=1: the daemons are still running. Stop each with:\n'
        for who in "${ALL[@]}"; do
            printf '  %s -home %s -endpoint %s shutdown\n' "$(native "$BIN/relvia$EXE")" \
                "$(native "$RUN/home/$who")" "$(endpoint "$who")"
        done
        return
    fi
    for who in "${ALL[@]}"; do r "$who" shutdown >/dev/null 2>&1 || true; done
    sleep 1
    for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
}

step "Building relviad and relvia $VERSION"
mkdir -p "$BIN"
(cd "$ROOT/daemon" && CGO_ENABLED=0 go build \
    -ldflags "-X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Version=$VERSION" \
    -o "$(native "$BIN")/" ./cmd/relviad ./cmd/relvia)

step "Building relvia-capture"
cmake -S "$(native "$HERE/capture")" -B "$(native "$WORK/build")" -G Ninja -DCMAKE_BUILD_TYPE=Release >/dev/null
cmake --build "$(native "$WORK/build")" --target relvia-capture

step "Creating the shared files"
rm -rf "$RUN"
mkdir -p "$RUN/data"
while IFS=$'\t' read -r size when path; do
    case "$size" in '#'* | '') continue ;; esac
    mkdir -p "$(dirname "$RUN/data/$path")"
    truncate -s "$size" "$RUN/data/$path"
    touch -d "$when" "$RUN/data/$path"
done <"$HERE/files.tsv"

step "Starting the daemons"
trap cleanup EXIT
for who in "${ALL[@]}"; do
    home="$RUN/home/$who"
    mkdir -p "$home" "$RUN/downloads/$who"
    # A fixed identity: the same fingerprints, and the same colours in the
    # download's chunk map, every time. The seed is public: these keys are
    # for screenshots on loopback and nothing else.
    seed=$(printf 'relvia screenshots %s' "$who" | sha256sum | cut -c1-64)
    der="302e020100300506032b657004220420$seed"
    {
        echo "-----BEGIN PRIVATE KEY-----"
        printf "$(sed 's/../\\x&/g' <<<"$der")" | base64 -w0
        printf '\n-----END PRIVATE KEY-----\n'
    } >"$home/identity-key.pem"
    "$BIN/relviad$EXE" -home "$(native "$home")" -endpoint "$(endpoint "$who")" \
        -peer-listen "127.0.0.1:$(port "$who")" -quiet >"$RUN/$who.log" 2>&1 &
    PIDS+=($!)
done
for who in "${ALL[@]}"; do
    wait_for 20 "${NAME[$who]}'s daemon" r "$who" status
    r "$who" net set --upnp off --lan off --stun off --address "127.0.0.1:$(port "$who")" >/dev/null
    r "$who" setup --name "${NAME[$who]}" --download-dir "$(native "$RUN/downloads/$who")" \
        --share-downloads off --update-check off --yes >/dev/null
done

step "Sharing folders and adding friends"
D=$RUN/data
r sam shares add --name Photos "$(native "$D/sam/Photos")" >/dev/null
r sam shares add --name Software "$(native "$D/sam/Software")" >/dev/null
r priya shares add --name "Lisbon 2026" "$(native "$D/priya/Lisbon 2026")" >/dev/null
r priya shares add --name Recipes "$(native "$D/priya/Recipes")" >/dev/null
r jonas shares add --name Videos "$(native "$D/jonas/Videos")" >/dev/null
r jonas shares add --name ISOs "$(native "$D/jonas/ISOs")" >/dev/null
r mei shares add --name Camera "$(native "$D/mei/Camera")" >/dev/null
for who in "${FRIENDS[@]}"; do
    r alex friends add "$(r "$who" code)" >/dev/null
    r "$who" friends add "$(r alex code)" >/dev/null
done
r alex shares add --name Photos "$(native "$D/alex/Photos")" >/dev/null
r alex shares add --name Music "$(native "$D/alex/Music")" >/dev/null
r alex shares add --name Family --friends "$(fingerprint priya)" "$(native "$D/alex/Family")" >/dev/null
ALEX=$(fingerprint alex)

step "Waiting for indexing and file lists"
# 56 results: everyone's Lisbon files, the drone footage from three friends.
search_ready() {
    local out
    out=$(r alex search --limit 200 lisbon) || return 1
    grep -q '3 friends, 3 online' <<<"$out" && grep -q 'Mei' <<<"$out" && [ "$(wc -l <<<"$out")" -ge 57 ]
}
wait_for 120 "Alex to see everyone's files" search_ready
wait_for 60 "Alex's own indexing" alex_has 'State:.*idle' index

step "Taking Mei offline"
r mei shutdown >/dev/null
wait_for 30 "Mei to show as offline" alex_has 'Mei offline' friends

step "Downloading"
r alex downloads settings --max 3 >/dev/null
for who in sam priya jonas; do r "$who" friends limit "$ALEX" --up 8M >/dev/null; done
r alex get Priya "Lisbon 2026/Lisbon itinerary.pdf" >/dev/null
wait_for 60 "the itinerary to finish" alex_has 'itinerary completed' downloads
# Fast until the drone footage is about 40% done, then slow, so the
# screenshots catch everything mid-download at speeds that hold still. Sam
# sends to three downloads at once, so gets a little more. The panorama is
# queued (three run at once) and its only source, Mei, is offline.
r alex get Sam "Photos/2026-09 Lisbon/Lisbon drone footage.mp4" >/dev/null
r alex get Sam "Photos/2026-09 Lisbon/Lisbon trip highlights.mp4" >/dev/null
r alex get Jonas "ISOs/debian-13.2.0-amd64-netinst.iso" >/dev/null
r alex get Mei "Camera/2026-09 Lisbon/Lisbon panorama.tif" >/dev/null
drone_far() { local p; p=$(percent "Lisbon drone footage.mp4"); [ -n "$p" ] && [ "$p" -ge 40 ]; }
wait_for 180 "the drone footage to reach 40%" drone_far
r sam friends limit "$ALEX" --up 1500K >/dev/null
for who in priya jonas; do r "$who" friends limit "$ALEX" --up 1M >/dev/null; done
sleep 30

# The speeds still swing (Sam's capped upload is shared by three downloads),
# and a moment where one download crawls shows "2 h 17 min" left. steady:
# every active download has a speed and under an hour left.
steady() {
    local out line
    out=$(r alex downloads) || return 1
    out=$(grep -E ' active$' <<<"$out") || return 1
    while IFS= read -r line; do
        grep -q '/s' <<<"$line" || return 1
        if grep -qE ' [0-9]+h[0-9]' <<<"$line"; then return 1; fi
    done <<<"$out"
}

step "Capturing"
SHOTS="$RUN/shots"
for scheme in light dark; do
    wait_for 180 "steady download speeds" steady
    r alex downloads
    "$WORK/build/relvia-capture$EXE" --endpoint "$(endpoint alex)" --out "$(native "$SHOTS")" --scheme "$scheme"
done
mkdir -p "$OUT"
cp "$SHOTS"/*.png "$OUT/"
step "Done: $(ls "$SHOTS" | wc -l) images in $OUT"
