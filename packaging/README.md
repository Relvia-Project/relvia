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
