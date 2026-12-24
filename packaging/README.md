# Packaging

Release builds of Relvia. Everything is written to `packaging/out/` (ignored by Git). Pass the
version being released, e.g. `1.2.3`.

| What | How | Output |
|------|-----|--------|
| Daemon: static tarballs (Linux amd64, arm64, armv7), Windows zip, `relvia-daemon` .deb and .rpm | `scripts/release/daemon.sh 1.2.3` (needs Go; runs anywhere with `sh`) | `relvia-daemon_1.2.3_linux_amd64.tar.gz`, `relvia-daemon_1.2.3_amd64.deb`, … |
| `relvia-gui` .deb | `docker run --rm -v "$PWD:/src" -w /src debian:trixie sh scripts/release/gui-deb.sh 1.2.3` (use the Debian or Ubuntu release you are targeting) | `relvia-gui_1.2.3_amd64.deb` |
| AppImage (app and daemon in one file, glibc 2.35+) | `docker run --rm -v "$PWD:/src" -w /src ubuntu:22.04 sh scripts/release/appimage.sh 1.2.3` | `Relvia-1.2.3-x86_64.AppImage` |
| Windows installer (app, daemon, or both) | `scripts\release\windows.ps1 -Version 1.2.3` with `QT_DIR` and `MINGW_DIR` set; uses Inno Setup 6 if installed, otherwise Docker | `Relvia-1.2.3-setup.exe` |
| macOS disk image (app and daemon, Apple silicon, macOS 12+) | `scripts/release/macos.sh 1.2.3` with `QT_DIR` set, on a Mac with Apple silicon; or run the **macOS package** workflow by hand (below) | `Relvia-1.2.3-arm64.dmg` |
| Docker image (amd64, arm64, armv7) | `docker buildx build --pull -f packaging/docker/Dockerfile --platform linux/amd64,linux/arm64,linux/arm/v7 --build-arg VERSION=1.2.3 -t relvia:1.2.3 .` (multi-platform needs a `docker-container` builder, or build one platform at a time) | image |

## Releasing

Releases are built on GitHub Actions ([release.yml](../.github/workflows/release.yml)), on the
GitHub mirror of the Forgejo repository. Tag a commit on `main` in Forgejo with an annotated
tag, and push the tag; the mirror passes it on:

```sh
./deploy.sh 1.2.3        # deploy.bat 1.2.3 on Windows
git push origin v1.2.3   # or ./deploy.sh --push 1.2.3 in one go
```

`deploy.sh` checks that `main` is clean and matches `origin/main`, then tags it with the
message `Relvia 1.2.3`, tables linking to every file the release will have (the same
names as above, at GitHub's fixed download address for the tag), the hash and subject of
every commit since the previous release
(the previous stable tag for a stable release, the previous tag of any kind for a
prerelease) grouped by the area in the subject, and a link to the full changelog on GitHub. `--dry-run` only prints the message, `--edit` opens it in Git's editor first to
add a summary, `--security` adds `[security]` (below), and `--since TAG` lists the commits
since another tag. `./deploy.sh --help` lists every option.

The workflow runs CI and builds the packages in the table above at the same time. Only when CI
has passed does it push the Docker image to `ghcr.io/<owner>/relvia` (`1.2.3` and `latest`), and
only when everything has succeeded does it go on: it publishes the GitHub release with the tag
message as its notes, and last uploads the update manifest (`v1.json`, written by
`scripts/release/manifest.sh`) to the site, which serves it as
`https://relvia.drakai.xyz/update/v1.json`. Daemons that check for updates announce the
release from then on. Put `[security]` in the tag message for a release that fixes a
security problem: the notice says so and can't be dismissed for good. A tag like
`v1.3.0-rc1` makes a prerelease: no `latest` image and no manifest.

GitHub sometimes has no macOS runner free and gives up on a macOS job after 15 minutes. Outside
releases the **macOS CI** run is then cancelled, but a release fails, as its notes link to the
macOS image. Use **Re-run failed jobs** on the run to try again.

The macOS image can also be built without a release or a Mac: run the **macOS package** workflow
([macos.yml](../.github/workflows/macos.yml)) from the **Actions** tab. The run then has the
image and screenshots of the app (the first run and the main window) attached.

### Repository settings on GitHub

| Kind | Name | Value |
|------|------|-------|
| Variable | `DEPLOY_HOST` | the SSH host that serves relvia.drakai.xyz |
| Variable | `DEPLOY_USER` | the account the manifest is uploaded as |
| Variable | `DEPLOY_PORT` | optional, default 22 |
| Variable | `DEPLOY_PATH` | optional: the folder `v1.json` goes in, as the account sees it over SFTP (default `/web/update`) |
| Variable | `QT_VERSION_WINDOWS` | optional: the Qt the Windows CI and installer use (default 6.8.3) |
| Secret (environment `release`) | `DEPLOY_SSH_KEY` | that account's private key, used for nothing else |
| Secret (environment `release`) | `DEPLOY_KNOWN_HOSTS` | the server's host key, as `ssh-keyscan -t ed25519 HOST` prints it (check it against the server) |

Create the `release` environment under **Settings ▸ Environments** and restrict it to tags
`v*`, so only the release job can read the key. GHCR needs no secret: the workflow uses its
own token. After the first release, make the `relvia` package public under the account's
**Packages**.

### The site

The manifest is uploaded over SFTP, which a jailed hosting-panel account has even when rsync
isn't installed in its jail. The workflow uploads `v1.json.tmp` and renames it over `v1.json`
(OpenSSH's atomic rename), so a daemon never reads half a manifest.

Make a key for nothing else:

```sh
ssh-keygen -t ed25519 -N '' -C relvia-release -f relvia-deploy
```

**ISPConfig:** under the relvia.drakai.xyz website, add a shell user with **Chroot Shell** set
to Jailkit, and paste `relvia-deploy.pub` into its SSH key field. Inside the jail the website's
document root is `/web`, so the default `DEPLOY_PATH` of `/web/update` is the site's
`/update/` folder; create that folder first. The key can change anything in that website, so
give relvia.drakai.xyz a website of its own rather than sharing one.

**A server you manage yourself:** a user of its own, with the key confined to SFTP inside the
folder, is tighter. In `sshd_config`:

```
Match User relvia-deploy
    ChrootDirectory /var/www/relvia
    ForceCommand internal-sftp
    AllowTcpForwarding no
    X11Forwarding no
```

`/var/www/relvia` must belong to root; `update/` inside it belongs to `relvia-deploy`. Set
`DEPLOY_PATH` to `/update`.

Either way, put the private key (`relvia-deploy`) in the `DEPLOY_SSH_KEY` secret, then delete
it locally.

The site serves `/update/v1.json` from that folder as `application/json`, with `ETag` or
`Last-Modified` (most servers send them for static files), and redirects
`/releases/<version>` to `https://github.com/<owner>/<repo>/releases/tag/v<version>` and
`/download` to `…/releases/latest`.

### The website

`website/` is the site's front page. [website.yml](../.github/workflows/website.yml) deploys it
whenever a commit to `main` changes it (or by hand, from the **Actions** tab), independent of
releases. It uses rsync over SSH as the same account, so rsync must be installed on the server
and reachable for that account: in an ISPConfig jail, add it to the jail; the
`ForceCommand internal-sftp` setup above rules it out. Only changed files are sent, and nothing
on the server is deleted, so `update/v1.json` and the hosting panel's own files stay. A file
removed from `website/` has to be removed from the server by hand.

| Kind | Name | Value |
|------|------|-------|
| Variable | `WEBSITE_PATH` | optional: the site's document root, as the account sees it over SSH (default `/web`) |
| Secret (environment `website`) | `DEPLOY_SSH_KEY`, `DEPLOY_KNOWN_HOSTS` | the same values as in `release` |

`DEPLOY_HOST`, `DEPLOY_USER` and `DEPLOY_PORT` are shared with the release. Create the
`website` environment restricted to the `main` branch: the `release` environment only lets
`v*` tags read the key.

## Third-party licenses

Every package carries `LICENSE` and the licenses of what it bundles, written at build time by
`daemon/tools/notices` (see its doc comment), which fails rather than leave something out:

| Package | What it bundles | Where the notices go |
|---------|-----------------|----------------------|
| Tarballs, Windows zip | Go and its modules | `THIRD-PARTY-NOTICES.txt` |
| `relvia-daemon` .deb/.rpm | Go and its modules | `/usr/share/doc/relvia-daemon/THIRD-PARTY-NOTICES` |
| Docker image | Go and its modules | `/usr/share/doc/relvia/` |
| Windows installer | Go and its modules (daemon); Qt and what it contains, the MinGW runtime DLLs (app) | `licenses\` in the install folder |
| AppImage | Go and its modules; Qt and what it contains; ICU; the system libraries linuxdeploy copies | `usr/share/doc/relvia/`, `usr/share/doc/<debian-package>/copyright` |
| macOS app | Go and its modules; Qt and what it contains | `Contents/Resources/licenses/` in the app |
| `relvia-gui` .deb | nothing: it uses the distribution's Qt | |

- **Go** (`notices go`): every module linked into `relviad` and `relvia` for that platform,
  with the license files beside the linked code, plus Go's own license. A new dependency
  needs nothing, unless it has no license file, which fails the build.
- **Qt** (`notices qt`): the Qt libraries and plugins in the package, and the third-party
  components inside them according to the SBOM Qt installs in `<prefix>/sbom`, with the texts
  of their licenses: from the SBOM, or from [licenses/](licenses/README.md). A Qt upgrade that
  brings a new license fails the build until its text is added there.
- **MinGW runtime** (Windows): `windows.ps1` writes the notice from the license files in
  `MINGW_DIR\licenses`.
- **AppImage system libraries**: `appimage.sh` copies each one's Debian `copyright` file, and
  fails for a library that is neither Qt's nor from a Debian package. ICU comes with Qt; its
  license is in [licenses/](licenses/README.md) for the ICU version Qt ships.

The app's **Help ▸ About Relvia** names Qt and its license, and links to the licenses folder
when one is installed beside it. Not covered: the AppImage runtime, the small program at the
start of the `.AppImage` file that mounts the rest, which comes from the AppImage project.

## Files

- `licenses/`: license texts for the Qt notices (above).
- `docker/`: the daemon image and an example Compose file. See [docs/headless.md](../docs/headless.md).
- `systemd/`: per-user and system-wide units for `relviad`, and the `relvia` system user.
- `linux/`: the desktop entry, the `relvia-daemon` nfpm definition and its post-install script.
- `windows/relvia.iss`: the Inno Setup script. It installs for the current user without
  administrator rights (or for everyone, if chosen), with these choices:
  - **App and daemon**: the usual install. The app starts the daemon when it opens.
  - **App only**: to control a daemon on a NAS or another computer.
  - **Daemon only**: runs `relviad` in the background at sign-in. Control it with the `relvia`
    command or a paired app on another computer.
  - **Run the daemon as a Windows service** (a task, offered only when installing for everyone):
    one daemon for the whole computer, also while nobody is signed in, instead of one per user
    at sign-in. Setup runs `relvia service install --session-user`, so the user signed in to
    the session (not an administrator whose password elevated setup) may control it, and
    nobody else until `relvia service allow-user NAME`. They can use it from their next
    sign-in. Upgrades stop and restart the service; uninstalling removes it and its group,
    and keeps its data in `%ProgramData%\Relvia`. Silently:
    `/ALLUSERS /MERGETASKS=service`.
  - **Allow friends to connect through Windows Firewall** (a task): adds an inbound rule for
    `relviad.exe`, on any port, and removes other inbound rules for it, such as the blocking ones
    Windows adds when its own prompt is dismissed. It's on when installing for everyone. For one
    user it's off, and choosing it shows one administrator (UAC) prompt; the rest of setup stays
    unelevated. Upgrades ask again only if the rule is gone. Uninstalling removes the rule, except
    silently for one user, which can't ask. Silently: `/MERGETASKS=firewall` (one user), or
    `/ALLUSERS`, where it's on already.
- `macos/Info.plist.in`: what macOS reads about the app: its version, icon, the oldest macOS it
  runs on, and the texts of permission prompts. `Relvia.app` holds the app (`relvia-gui`), the
  daemon and the CLI in `Contents/MacOS`. It has only an ad-hoc signature, which Apple silicon
  requires but which names no developer: users have to allow the app by hand
  ([README](../README.md#macos)), and macOS may ask for folder permissions again after an update.
- `icons/`: `relvia.svg` is the logo, and `gui/src/views/AppIcon.cpp` draws the same shapes for
  the window and tray icons. The PNGs, `relvia.ico` and `relvia.icns` are rendered from `AppIcon.cpp` by the
  `relvia-render-icons` target. Change both after changing the logo, then rebuild the icons.

On Windows the release daemon is built as a GUI-subsystem program (`-H windowsgui`), so starting
it at sign-in doesn't open a console window. It logs to its log folder; read it with
`relvia log` or in the app under **Settings ▸ Advanced**.
