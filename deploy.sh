#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
#
# Tags a release: an annotated tag on main whose message lists the commits
# since the previous release. Pushing the tag to origin starts the release
# workflow (.github/workflows/release.yml), which uses the message as the
# release notes. See packaging/README.md. On Windows, run deploy.bat.
set -eu

# Where releases are published (the GitHub mirror), for the changelog link.
github=https://github.com/Relvia-Project/relvia

usage() {
    cat <<'EOF'
Usage: deploy.sh [options] VERSION

Creates the annotated tag vVERSION on main. Its message links to the
release's downloads, lists the commits since the previous release, grouped
by the area in their subject, and links to the full changelog on GitHub.

  VERSION          1.2.3, or 1.2.3-rc1 for a prerelease (a leading v is fine)

Options:
  -n, --dry-run    print the tag message and create nothing
  -e, --edit       open the message in Git's editor before tagging, e.g. to
                   add a summary above the list of changes
  -s, --security   mark a release that fixes a security problem ([security])
  -p, --push       push the tag to origin, which starts the release
      --since TAG  list the commits since TAG, not since the previous release
  -h, --help       show this help

The previous release is the nearest earlier stable tag (v1.2.3) for a
stable release, and the nearest earlier tag of any kind for a prerelease.
EOF
}

die() {
    echo "deploy: $*" >&2
    exit 1
}

dry_run=false
edit=false
security=false
push=false
since=
version=
while [ $# -gt 0 ]; do
    case $1 in
    -n | --dry-run) dry_run=true ;;
    -e | --edit) edit=true ;;
    -s | --security) security=true ;;
    -p | --push) push=true ;;
    --since)
        [ $# -ge 2 ] || die "--since needs a tag"
        since=$2
        shift
        ;;
    --since=*) since=${1#--since=} ;;
    -h | --help)
        usage
        exit 0
        ;;
    -*) die "unknown option $1 (see --help)" ;;
    *)
        [ -z "$version" ] || die "one version only (see --help)"
        version=${1#v}
        ;;
    esac
    shift
done
[ -n "$version" ] || {
    usage >&2
    exit 2
}

# The same patterns the release workflow accepts.
if printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]{0,6})\.(0|[1-9][0-9]{0,6})\.(0|[1-9][0-9]{0,6})$'; then
    stable=true
elif printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-[0-9A-Za-z.]+$'; then
    stable=false
else
    die "$version isn't a version (1.2.3 or 1.2.3-rc1)"
fi
tag=v$version

cd "$(dirname "$0")"

# The tag goes on the main that origin has: the workflow checks out the
# tagged commit, and the mirror only passes on what origin has.
branch=$(git symbolic-ref --quiet --short HEAD || true)
[ "$branch" = main ] || die "check out main first (on ${branch:-a detached HEAD})"
[ -z "$(git status --porcelain)" ] || die "the working tree has uncommitted changes"
git fetch --quiet --tags origin main
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] ||
    die "main and origin/main differ: push or pull first"
if git rev-parse --quiet --verify "refs/tags/$tag" >/dev/null; then
    die "$tag already exists"
fi

if [ -z "$since" ]; then
    if [ "$stable" = true ]; then
        since=$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude 'v*-*' HEAD 2>/dev/null || true)
    else
        since=$(git describe --tags --abbrev=0 --match 'v[0-9]*' HEAD 2>/dev/null || true)
    fi
else
    git rev-parse --quiet --verify "refs/tags/$since" >/dev/null || die "no tag $since"
fi

if [ -n "$since" ]; then
    range=$since..HEAD
    heading="## Changes since $since"
    changelog=$github/compare/$since...$tag
else
    range=HEAD
    heading="## Changes"
    changelog=$github/commits/$tag
fi
changes=$(git log --reverse --no-merges --format='%h %s' "$range")
[ -n "$changes" ] || die "no commits since $since"
count=$(printf '%s\n' "$changes" | wc -l | tr -d ' ')

# Groups the commits by the area in their subject ("daemon: …"), the
# largest group first; commits without one go last, under Other. Each
# group keeps the commits in the order they were made.
group_changes() {
    awk '
    {
        hash = $1
        subject = substr($0, length(hash) + 2)
        area = "Other"
        if (match(subject, /^[a-z0-9][a-z0-9 ,.\/_-]*: /)) {
            area = substr(subject, 1, RLENGTH - 2)
            subject = substr(subject, RLENGTH + 1)
        }
        if (!(area in n)) order[++areas] = area
        n[area]++
        lines[area] = lines[area] "- " hash " " subject "\n"
    }
    END {
        # Insertion sort: more commits first, then first seen; Other last.
        for (i = 2; i <= areas; i++) {
            a = order[i]
            for (j = i - 1; j >= 1 && before(a, order[j]); j--) order[j + 1] = order[j]
            order[j + 1] = a
        }
        for (i = 1; i <= areas; i++) {
            if (i > 1) print ""
            print "### " order[i]
            print ""
            printf "%s", lines[order[i]]
        }
    }
    function before(a, b) {
        if (a == "Other" || b == "Other") return b == "Other" && a != "Other"
        return n[a] > n[b]
    }'
}

# Links to the release's files, which GitHub serves at a fixed address
# from the moment the release is published. The names must match what
# scripts/release/ writes (the .rpm names are nfpm's, release 1).
downloads() {
    base=$github/releases/download/$tag
    image=ghcr.io/$(printf '%s' "${github#https://github.com/}" | tr '[:upper:]' '[:lower:]')
    link() { printf '[%s](%s/%s)' "${2:-$1}" "$base" "$1"; }
    if [ "$stable" = true ]; then latest=' (or `:latest`)'; else latest=; fi

    echo "## Downloads"
    echo
    echo "| You have | Download |"
    echo "|---|---|"
    echo "| Windows 10 or 11 | $(link "Relvia-$version-setup.exe") |"
    echo "| A Mac with Apple silicon, macOS 12 or newer (experimental) | $(link "Relvia-$version-arm64.dmg") |"
    echo "| Linux, most distributions from about 2022 on | $(link "Relvia-$version-x86_64.AppImage") |"
    echo "| Debian 13, or Ubuntu with Qt 6.8 or newer | $(link "relvia-gui_${version}_amd64.deb") and $(link "relvia-daemon_${version}_amd64.deb") |"
    echo "| Fedora, openSUSE and other RPM systems | $(link "relvia-daemon-$version-1.x86_64.rpm"), with the AppImage for the app |"
    echo "| A NAS with Docker | \`docker pull $image:$version\`$latest |"
    echo
    echo "**Daemon only, for servers and NAS without Docker:**"
    echo
    echo "| | amd64 | arm64 | 32-bit ARM |"
    echo "|---|---|---|---|"
    echo "| Debian, Ubuntu | $(link "relvia-daemon_${version}_amd64.deb" .deb) | $(link "relvia-daemon_${version}_arm64.deb" .deb) | $(link "relvia-daemon_${version}_armhf.deb" .deb) |"
    echo "| Fedora, openSUSE | $(link "relvia-daemon-$version-1.x86_64.rpm" .rpm) | $(link "relvia-daemon-$version-1.aarch64.rpm" .rpm) | $(link "relvia-daemon-$version-1.armv7hl.rpm" .rpm) |"
    echo "| Any other Linux | $(link "relvia-daemon_${version}_linux_amd64.tar.gz" .tar.gz) | $(link "relvia-daemon_${version}_linux_arm64.tar.gz" .tar.gz) | $(link "relvia-daemon_${version}_linux_armv7.tar.gz" .tar.gz) |"
    echo
    echo "The [README]($github#installing) has installation steps for each platform. [Running Relvia on a NAS or server]($github/blob/main/docs/headless.md) covers Docker, systemd, ports and pairing."
}

message=$(mktemp)
trap 'rm -f "$message"' EXIT
{
    echo "Relvia $version"
    echo
    if [ "$security" = true ]; then
        echo "[security] This release fixes a security problem."
        echo
    fi
    downloads
    echo
    echo "$heading"
    echo
    printf '%s\n' "$changes" | group_changes
    echo
    echo "**Full changelog**: $changelog"
} >"$message"

if [ "$dry_run" = true ]; then
    cat "$message"
    exit 0
fi

# The message has Markdown headings, which Git's default cleanup would
# take for comments and drop, so it is edited here and kept as written.
if [ "$edit" = true ]; then
    editor=$(git var GIT_EDITOR)
    eval "$editor \"\$message\""
    grep -q '[^[:space:]]' "$message" || die "the message is empty: no tag created"
fi
git tag --annotate --cleanup=whitespace --file "$message" "$tag"
if [ "$count" = 1 ]; then commits="1 commit"; else commits="$count commits"; fi
echo "Created $tag on $(git rev-parse --short HEAD) ($commits):"
echo
printf '%s\n' "$(git tag --list --format='%(contents)' "$tag")" | sed 's/^/    /'
echo

if [ "$push" = true ]; then
    git push origin "refs/tags/$tag"
    echo "Pushed $tag: the release workflow starts once the mirror passes it on."
else
    echo "Check it, then push it to start the release:"
    echo "    git push origin $tag"
    echo "or remove it with: git tag -d $tag"
fi
