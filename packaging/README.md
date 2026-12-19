# Packaging

Release builds of Relvia. Everything is written to `packaging/out/` (ignored by Git). Pass the
version being released, e.g. `1.2.3`.

| What | How | Output |
|------|-----|--------|
| Daemon: static tarballs (Linux amd64, arm64, armv7), Windows zip, `relvia-daemon` .deb and .rpm | `scripts/release/daemon.sh 1.2.3` (needs Go; runs anywhere with `sh`) | `relvia-daemon_1.2.3_linux_amd64.tar.gz`, `relvia-daemon_1.2.3_amd64.deb`, … |
| `relvia-gui` .deb | `docker run --rm -v "$PWD:/src" -w /src debian:trixie sh scripts/release/gui-deb.sh 1.2.3` (use the Debian or Ubuntu release you are targeting) | `relvia-gui_1.2.3_amd64.deb` |
| AppImage (app and daemon in one file, glibc 2.35+) | `docker run --rm -v "$PWD:/src" -w /src ubuntu:22.04 sh scripts/release/appimage.sh 1.2.3` | `Relvia-1.2.3-x86_64.AppImage` |
| Windows installer (app, daemon, or both) | `scripts\release\windows.ps1 -Version 1.2.3` with `QT_DIR` and `MINGW_DIR` set; uses Inno Setup 6 if installed, otherwise Docker | `Relvia-1.2.3-setup.exe` |
| Docker image (amd64, arm64, armv7) | `docker buildx build --pull -f packaging/docker/Dockerfile --platform linux/amd64,linux/arm64,linux/arm/v7 --build-arg VERSION=1.2.3 -t relvia:1.2.3 .` (multi-platform needs a `docker-container` builder, or build one platform at a time) | image |

## Releasing

Releases are built on GitHub Actions ([release.yml](../.github/workflows/release.yml)), on the
GitHub mirror of the Forgejo repository. Tag a commit on `main` in Forgejo with an annotated
tag, and push the tag; the mirror passes it on:

```sh
git tag -a v1.2.3 -m "Relvia 1.2.3

What changed, for the release notes."
git push origin v1.2.3
```

The workflow runs CI, builds everything in the table above, pushes the Docker image to
`ghcr.io/<owner>/relvia` (`1.2.3` and `latest`), publishes the GitHub release with the tag
message as its notes, and last uploads the update manifest (`v1.json`, written by
`scripts/release/manifest.sh`) to the site, which serves it as
`https://relvia.drakai.xyz/update/v1.json`. Daemons that check for updates announce the
release from then on. Put `[security]` in the tag message for a release that fixes a
security problem: the notice says so and can't be dismissed for good. A tag like
`v1.3.0-rc1` makes a prerelease: no `latest` image and no manifest.

### Repository settings on GitHub

| Kind | Name | Value |
|------|------|-------|
| Variable | `DEPLOY_HOST` | the SSH host that serves relvia.drakai.xyz |
| Variable | `DEPLOY_USER` | the account the manifest is uploaded as |
| Variable | `DEPLOY_PORT` | optional, default 22 |
| Variable | `QT_VERSION_WINDOWS` | optional: the Qt the Windows CI and installer use (default 6.8.3) |
| Secret (environment `release`) | `DEPLOY_SSH_KEY` | that account's private key, used for nothing else |
| Secret (environment `release`) | `DEPLOY_KNOWN_HOSTS` | the server's host key, as `ssh-keyscan -t ed25519 HOST` prints it (check it against the server) |

Create the `release` environment under **Settings ▸ Environments** and restrict it to tags
`v*`, so only the release job can read the key. GHCR needs no secret: the workflow uses its
own token. After the first release, make the `relvia` package public under the account's
**Packages**.

### The site

The manifest is uploaded with `rsync` over SSH by a key that can only write one folder. On the
web server:

```sh
sudo useradd --system --create-home --shell /bin/sh relvia-deploy
sudo install -d -o relvia-deploy -m 755 /var/www/relvia/update
ssh-keygen -t ed25519 -N '' -C relvia-release -f relvia-deploy   # on your computer
```

Then in `~relvia-deploy/.ssh/authorized_keys`, one line (`rrsync` comes with rsync; Debian
has it in `/usr/bin`):

```
command="/usr/bin/rrsync -wo /var/www/relvia/update",restrict ssh-ed25519 AAAA… relvia-release
```

`-wo` allows writing only, inside that folder. Put the private key (`relvia-deploy`) in the
`DEPLOY_SSH_KEY` secret, then delete it locally. rsync writes a temporary file and renames
it, so a daemon never reads half a manifest.

The site serves `/update/v1.json` from that folder as `application/json`, with `ETag` or
`Last-Modified` (most servers send them for static files), and redirects
`/releases/<version>` to `https://github.com/<owner>/<repo>/releases/tag/v<version>` and
`/download` to `…/releases/latest`.

## Files

- `docker/`: the daemon image and an example Compose file. See [docs/headless.md](../docs/headless.md).
- `systemd/`: per-user and system-wide units for `relviad`, and the `relvia` system user.
- `linux/`: the desktop entry, the `relvia-daemon` nfpm definition and its post-install script.
- `windows/relvia.iss`: the Inno Setup script. It installs for the current user without
  administrator rights (or for everyone, if chosen), with these choices:
  - **App and daemon**: the usual install. The app starts the daemon when it opens.
  - **App only**: to control a daemon on a NAS or another computer.
  - **Daemon only**: runs `relviad` in the background at sign-in. Control it with the `relvia`
    command or a paired app on another computer.
- `icons/`: rendered from `gui/src/views/AppIcon.cpp` by the `relvia-render-icons` target. Rebuild
  them after changing the logo.

On Windows the release daemon is built as a GUI-subsystem program (`-H windowsgui`), so starting
it at sign-in doesn't open a console window. It logs to its log folder; read it with
`relvia log` or in the app under **Settings ▸ Advanced**.
