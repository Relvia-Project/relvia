# Relvia GUI

Qt 6 Widgets desktop client for the Relvia daemon. Requires Qt **6.8 or newer**
(Widgets, Network, Test), CMake 3.21+ and Ninja.

## Building on Windows (Qt MinGW kit)

Build with the MinGW toolchain that ships with Qt (`C:\Qt\Tools\mingw…`), not
another MinGW on your `PATH`; mixing C++ runtimes causes link errors or crashes.

1. Copy `CMakeUserPresets.example.json` to `CMakeUserPresets.json` (gitignored)
   and adjust the Qt and MinGW paths if your install differs.
2. Configure, build and test:

   ```sh
   cmake --preset win-debug
   cmake --build --preset win-debug
   ctest --preset win-debug
   ```

3. Run it: `cmake --build --preset win-debug --target run`. The preset puts
   Qt's DLLs on `PATH`.

## Building on Linux

Install Qt 6.8+ development packages (Debian 13: `qt6-base-dev`), then:

```sh
cmake --preset debug
cmake --build --preset debug
ctest --preset debug
```

## Building on macOS

Install Qt 6.8+ (the macOS kit), CMake, Ninja and Xcode's command line tools, then
use the same presets as on Linux, telling CMake where Qt is:

```sh
cmake --preset debug -DCMAKE_PREFIX_PATH=~/Qt/6.8.3/macos
cmake --build --preset debug
ctest --preset debug
```

Qt 6.8.3 doesn't link with the macOS 26 SDK (it wants the AGL framework, which is
gone); use an older Xcode or a newer Qt.

The build makes `relvia-gui.app`, which uses the Qt it was built with.
`scripts/release/macos.sh` makes one that runs on other Macs.

## Running against a daemon

The GUI connects to the local daemon's default endpoint, and starts `relviad`
if nothing is listening. It looks for `relviad` in `--daemon <path>`, then
`$RELVIA_DAEMON`, next to the GUI executable, and on `PATH`.

| Option | Meaning |
|---|---|
| `--endpoint <name>` | Connect to a different endpoint (a pipe name or socket path). Use this for a daemon started with `--home` or `--endpoint`. |
| `--daemon <path>` | The `relviad` binary to start. |
| `--no-start-daemon` | Never start a daemon. |

For development with a throwaway daemon:

```sh
relviad --home /tmp/relvia-dev --endpoint relvia-dev
relvia-gui --endpoint relvia-dev --no-start-daemon
```

The `daemonclient` test also runs end-to-end against a real daemon when
`RELVIA_DAEMON` points at a `relviad` binary.
