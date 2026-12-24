# Working on Relvia

Rules and practical notes for anyone changing this repository, people and coding agents alike.
[README.md](README.md) describes Relvia for its users; this file says how to work on it.

## Repository map

| Path | What it is |
|---|---|
| `daemon/` | Go module. |
| `daemon/cmd/relviad`, `daemon/cmd/relvia` | The daemon, and the CLI that drives it over the control API. |
| `daemon/internal/` | `control` (JSON-RPC server), `remote` (pairing, controllers), `api` (control API types), `peer` (QUIC, friends, NAT traversal, relaying), `index`, `filelist`, `search`, `transfer`, `store` (SQLite), `identity`, `config`, and smaller helpers. |
| `daemon/proto/` | Peer wire protocol (`.proto` files and generated Go code). |
| `daemon/tools/` | Development and release tools (a fake STUN server; `notices`, which writes the packages' third-party licenses). |
| `gui/` | Qt 6 Widgets client (CMake). |
| `gui/src/client/` | `relvia_client`: daemon connection, JSON-RPC, profiles, services. Qt Core and Network only, no widgets, unit-tested. |
| `gui/src/models/`, `gui/src/views/` | Item models; windows, pages and dialogs. |
| `gui/tests/` | Qt Test suites. `FakeDaemon.h` scripts daemon replies; `DaemonProcess.h` runs a real `relviad`. |
| `packaging/`, `scripts/release/` | Installers, AppImage, macOS disk image, .deb, Docker image, systemd units. |
| `deploy.sh`, `deploy.bat` | Tag a release (packaging/README.md, "Releasing"). |
| `scripts/ci/` | The CI steps, runnable locally. `scripts/nat/` is the NAT traversal test bed, `scripts/screenshots/` re-creates the website's screenshots. |
| `docs/` | User documentation (headless/NAS setup). |
| `website/` | The project's website, deployed by `website.yml` on every change to it on `main`. |
| `.github/workflows/` | CI (`ci.yml`, and `macos-ci.yml` for macOS), releases (`release.yml`), the macOS package (`macos.yml`, which releases call) and the website (`website.yml`) on GitHub Actions, which runs on the GitHub mirror of the Forgejo repository. CI only starts for changes to the paths listed in those two. A new folder the build or tests read must be added to both. |

## Building and testing

- **Daemon:** Go 1.26.12 or newer (`go.mod` enforces it). `cd daemon && CGO_ENABLED=0 go build
  -o bin/ ./cmd/...` builds `relviad` and `relvia`.
- **Daemon checks:** `scripts/ci/daemon.sh` runs `gofmt`, `go vet`, staticcheck,
  `go test -race` and cross-compiles every release target. All must be clean.
- **GUI:** Qt 6.8+, CMake 3.21+, Ninja; see [gui/README.md](gui/README.md) for presets. On
  Windows use the MinGW that ships with Qt.
- **GUI tests:** `ctest`. The end-to-end parts need `RELVIA_DAEMON` pointing at a freshly built
  `relviad`; without it they **skip silently**, so check for SKIP lines. On Linux without a
  display, set `QT_QPA_PLATFORM=offscreen`. The Secret Service test needs a session bus of its
  own (`dbus-run-session`, as `gui-linux.sh` uses when it's installed) and skips without one.
- **Linux from another OS:** `scripts/ci/gui-linux.sh` and `scripts/ci/daemon.sh` run in a
  `golang:1.26-trixie` container with `cmake ninja-build g++ qt6-base-dev dbus-daemon`. Debian
  13 ships Qt 6.8, so this also checks the Qt minimum.
- **macOS:** `scripts/ci/macos.sh` builds and tests the daemon and GUI. It needs a Mac, so
  usually only CI runs it. It has its own workflow (**macOS CI**), whose run is cancelled, not
  failed, when GitHub has no macOS runner free; a release fails instead.
- **Fuzzing:** `scripts/ci/fuzz.sh` runs every `Fuzz*` target briefly: the parsers that take
  input from friends, controllers or users. A new parser of such input gets a fuzz target.

## Git

- One commit per logical step, directly on `main`. No feature branches.
- Coding agents only commit locally and never push to `origin`. Pushing is up to the developer.
- Commits are attributed solely to the repository owner: no `Co-Authored-By` or
  "Generated with" trailers.
- Subject line `area: what changed`, with a lower-case area (`daemon`, `gui`, `peer`,
  `transfer`, `control`, `index`, `plan`, `ci`, …). The body explains why.

## Rules for all code

- Every source file starts with `SPDX-License-Identifier: GPL-3.0-or-later` (the license is
  GPL-3.0-or-later, copyright DrakiaXYZ).
- A bug fix comes with a test that fails without the fix.
- When behaviour changes, update the documentation it affects (README.md, `docs/`,
  `packaging/README.md`, `gui/README.md`) in the same commit.

## Daemon (Go)

- No cgo: release builds use `CGO_ENABLED=0`, so dependencies must be pure Go. That keeps the
  Linux binaries static and lets one machine build for every system. The one exception is the
  macOS folder watcher (`internal/index/watch_darwin.go`), as FSEvents needs cgo; everything
  must still compile for macOS without it.
- **Protobuf:** regenerate with `go generate ./proto` (buf in pure Go; no protoc). Never reuse
  or renumber a field number or message tag. New ones come out of the reserved ranges, which
  then shrink. Friends run mixed versions, so changes are additive; new peer capabilities are
  announced in `Hello.features`.

## GUI (C++20, Qt 6 Widgets)

- **Qt 6.8 is the minimum.** Development happens on newer Qt, but nothing newer than 6.8 may be
  used: check "since Qt 6.x" in the docs.
- `relvia_client` (`gui/src/client/`) must not depend on Qt Widgets or Gui.
- **User-visible text** goes through `tr()`. Until translations exist, write singular and
  plural forms out explicitly: `n == 1 ? tr("1 friend") : tr("%n friends", nullptr, n)`.
  Without a translator `%n` still becomes the number, but nothing picks the plural form, so
  `%n friend(s)` shows as written and `%n files` reads "1 files".
- Title case for window titles, buttons, menu items and actions, with an `&` accelerator and
  `…` when the action opens a dialog (`&Pair Again…`). Sentence case for messages, with
  typographic quotes (`“%1”`).

## Control API (daemon ↔ GUI and CLI)

GUIs and daemons are updated separately (a desktop GUI controlling a NAS, a Docker image that
follows `latest`), so mixed versions are normal. The API is versioned:

- **Additions are the normal case and don't change `APIVersion`.**
  - A new field in a result: clients default it when it's absent, as for `total` in paged
    lists and `setupDone` in `daemon.status`.
  - A new method, parameter, event or accepted value: add a name to
    `buildinfo.APIFeatures`, which `daemon.status` reports as `features`. The GUI checks
    `DaemonStatus::has()` before using it and hides or disables what the daemon lacks (with a
    hint that the daemon needs an update), rather than letting calls fail with "method not
    found". Feature names are never removed or reused.
- **A breaking change bumps `buildinfo.APIVersion`**: removing or renaming anything, or
  changing what a field or parameter means. Avoid it; prefer adding a new method or field
  beside the old one. A bump resets `APIFeatures` to empty.
- **Clients refuse versions they don't support.** The GUI's range is
  `DaemonStatus::MinApiVersion`–`MaxApiVersion`; outside it, it shows which side to update and
  never treats the daemon as connected. The CLI needs exactly its own `APIVersion`
  (`relvia status` still works, and warns).
- `daemon.status` (its `version`, `apiVersion` and `features` fields) and `auth.login` never
  change: the check depends on them.

- The API never assumes the GUI and daemon share a filesystem. Every path in it is a
  daemon-side path; the GUI translates to local paths only through path mappings.
- Friends can never use the control API, and controllers are never peers: separate trust
  lists on separate ports.
