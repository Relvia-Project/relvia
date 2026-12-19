# Relvia

Friend-to-friend file sharing for small, trusted groups: encrypted connections, friend codes,
fuzzy search across friends' shares, and multi-source chunked downloads. A headless daemon (Go)
does the work, and a native desktop GUI (C++/Qt 6) controls it, locally or remotely (e.g. a
daemon on a NAS).

See [PLAN.md](PLAN.md) for the architecture and roadmap, and [AGENTS.md](AGENTS.md) for how to
work on the code (build, test, commit and coding rules).

To run the daemon on a NAS or server (Docker, systemd), see [docs/headless.md](docs/headless.md).

## License

Copyright (C) 2026 DrakiaXYZ

This program is free software: you can redistribute it and/or modify it under the terms of the
GNU General Public License as published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without
even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
[LICENSE](LICENSE) file for details.

## Building

- **Daemon** (Go 1.26.12+): `cd daemon && go build -o bin/ ./cmd/...` produces `relviad`
  (the daemon) and `relvia` (the CLI).
- **GUI** (Qt 6.8+, CMake, Ninja): see [gui/README.md](gui/README.md).
- **CI checks locally:** `scripts/ci/daemon.sh`, `scripts/ci/gui-linux.sh` and
  `scripts/ci/windows.ps1` run the same steps as [the CI workflow](.github/workflows/ci.yml).
- **Releases** are built and published by [the release workflow](.github/workflows/release.yml)
  when a version tag reaches the GitHub mirror; see [packaging/README.md](packaging/README.md).
