# Website screenshots

`screenshots.sh` re-creates the six screenshots on relvia.drakai.xyz: the main window's Search,
Transfers and Browse ▸ My Shares pages, each in light and dark. Run it after a GUI change that
shows on those pages, look at the results, and copy them to the site.

```sh
scripts/screenshots/screenshots.sh [OUT_DIR]   # default OUT_DIR: website/img
```

It takes about two minutes and exits non-zero, with a message, if any step doesn't happen as
expected.

## Requirements

- **Run it on Windows** (in Git Bash). The site shows the Windows 11 look. It is written to work
  on Linux too (`QT_QPA_PLATFORM=offscreen` for a headless capture), but that is untested and
  would look different.
- Go 1.26, and a Qt 6.8+ kit with CMake, Ninja and its compiler: the same toolchain as the GUI
  build ([gui/README.md](../../gui/README.md)). Put the compiler and Ninja on `PATH`, and set
  `QT_DIR` to the Qt prefix if CMake can't find Qt by itself. Example for a typical Windows
  install:

  ```sh
  export PATH="/c/Qt/Tools/mingw1310_64/bin:/c/Qt/Tools/Ninja:$PATH"
  export QT_DIR=C:/Qt/6.12.0/mingw_64
  scripts/screenshots/screenshots.sh
  ```

  Use a Windows path (`C:/...`) for `QT_DIR`; the script converts it for `PATH`.
- Coreutils `truncate`, `touch -d`, `sha256sum` and `base64` (Git Bash has them).
- About 9 GB free in the work folder (`WORK`, default `$TMPDIR/relvia-screenshots`): the shared
  files are allocated, zero-filled files. Each run deletes and re-creates `WORK/run`; builds in
  `WORK/bin` and `WORK/build` are kept, so later runs are faster.
- UDP ports 47611–47615 free on 127.0.0.1 (`BASE_PORT` moves them). An installed Relvia is not
  affected: it uses other ports and control endpoints.

Other settings: `VERSION` (the daemon version shown in the status bar, default the latest git
tag) and `KEEP=1` (leave the daemons running afterwards, to rerun the capture by hand; the
script prints how to stop them).

## What it does

1. Builds `relviad` and `relvia` with `VERSION` stamped in, and `relvia-capture`
   ([capture/](capture/)): the GUI's own sources with a different `main`.
2. Creates the shared files from [files.tsv](files.tsv) (size, date, path). They are
   zero-filled, so files of equal size are the same file to Relvia. That is how three friends
   come to have the same drone video, and Sam and Priya the same trip photos.
3. Starts five daemons on loopback: **Alex** (the user in the screenshots) and friends **Sam,
   Priya, Jonas and Mei**. UPnP, STUN and LAN discovery are off, so nothing leaves the machine.
   Each identity key comes from a fixed seed (`sha256("relvia screenshots <name>")`), so the
   fingerprints are the same every run. These keys are public: never use them for anything
   else.
4. Shares folders, makes everyone Alex's friend, and shares Alex's `Family` folder with Priya
   only. Waits until Alex's search for "lisbon" returns all 56 results.
5. Takes Mei offline, so her files show as "(offline)" in Search.
6. Downloads, with each friend's upload to Alex capped: the itinerary (finishes), the drone
   video from three friends, the trip highlights, the Debian ISO, and Mei's panorama (queued:
   three downloads run at once, and Mei is offline). Uploads are fast until the drone video is
   40% done, then slow, so everything is mid-download when the window is captured. Before each
   capture it waits until every active download has a speed and under an hour left (speeds
   swing: Sam's capped upload is shared by three downloads), and fails after three minutes.
7. Runs `relvia-capture` once per colour scheme. It opens the real `MainWindow` connected to
   Alex's daemon, never on screen, sets up each page, and renders it at exactly 2× (the size
   on the site is half the image size). Then the images are copied to `OUT_DIR`.

| Image | Window (logical px) | Shows |
|---|---|---|
| `search-{light,dark}.png` | 1040 × 620 | Search for "lisbon", the drone video ("3 friends") selected |
| `transfers-{light,dark}.png` | 1040 × 580 | Transfers, the drone video selected: its three sources and chunk map |
| `myshares-{light,dark}.png` | 1040 × 480 | Browse ▸ My Shares, Show: What Sam sees (no Family folder) |

Keep the three the same width: the page shows them at the same width, so a narrower window
would come out at a larger scale than the others.

## Checking the results

Look at all six images before using them. Things to check:

- Search: 56 results, the drone video selected and "3 friends", Mei's files "(offline)", no
  column cut off.
- Transfers: itinerary Completed, three Downloading, panorama Queued; the detail pane lists
  Priya, Jonas and Sam; no speed of "0 bytes/s" and no time left in hours. The script waits
  for that, but the GUI reads the speeds a few seconds later, so rerun if one slipped through.
- My Shares: only Music and Photos, the summary "What Sam gets in your file list".
- Status bar: "Connected to daemon VERSION on alex-pc" and "3/4 friends online".

Then copy them to `website/img/` (the default `OUT_DIR` does this). The website is deployed by hand
and `website/` is kept out of Git, so the images are never committed. `website/index.html` uses
them in `<picture>` elements with the light image's `width` and `height`; if a window size
changes in `capture.cpp`, update those attributes (half the PNG's pixel size).

## Caveats

- **Not everything is identical between runs.** Search and My Shares come out pixel for pixel
  the same except the status bar's download speed. Transfers shows live numbers (speeds, time
  left, percentages, the chunk map's pattern), which differ slightly each run.
- **The chunk map's friend colours differ between runs, and between the light and dark
  images.** That's a GUI bug (`qHash` of the friend ID isn't stable across processes), listed
  in PLAN.md under "Known issues". When it is fixed, the colours become fixed too: the
  identities already are.
- **The capture relies on visible text.** `capture.cpp` finds views and combo boxes by column
  headers and items ("Sources", "Progress", "Saved to", "Damaged", "Modified", "My Shares",
  "What Sam sees") and selects rows by file name. If the GUI renames any of them, the capture
  fails with a message saying what it couldn't find; update `capture.cpp` to match.
- **The status bar is edited.** It names the daemon's computer, which would be the machine
  running the script, so the capture replaces it with "alex-pc" (`--host`). Nothing else is
  changed after the fact.
- **The "Saved to" column is hidden** in Transfers: it would show the work folder's path.
- **Don't set `QT_SCALE_FACTOR` or `QT_ENABLE_HIGHDPI_SCALING`.** The capture renders at 2×
  itself, whatever the display's scaling. Turning high-DPI scaling off makes fonts too large
  for their widgets.
- **Mei goes offline before her download is added.** If a friend goes offline in the middle of
  a download whose only source they are, the download shows a raw network error (PLAN.md,
  "Known issues"), which shouldn't be on the website.
- **A Relvia icon appears in the notification area** for a few seconds per capture: the main
  window creates its tray icon even though the window itself is never shown.
- The capture keeps its GUI settings in a temporary folder, so it never touches the settings of
  a Relvia GUI installed on the same machine, and vice versa.
