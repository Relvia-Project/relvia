# License texts for the release packages

The release scripts put these into the third-party notices of the packages that bundle Qt
(the Windows installer, the AppImage and the macOS app). See [packaging/README.md](../README.md), "Third-party
licenses".

- `spdx/<SPDX-ID>.txt`: the standard licenses that Qt's bundled components use, as Qt's SBOM
  names them. Copied unchanged from the SPDX License List
  (<https://github.com/spdx/license-list-data>, `text/`). SPDX's `LGPL-3.0-only` text
  includes the GPL version 3 it adds to. When a new Qt release uses a license that isn't
  here, `notices qt` fails and names it: add its text from the same place.
- `ICU-<version>.txt`: the `LICENSE` file of the ICU release that the Qt in the AppImage ships
  (from <https://github.com/unicode-org/icu>, `icu4c/LICENSE` at the release's tag).
  `appimage.sh` fails if Qt ships an ICU major version that has no file here.
