# Relvia

Relvia shares files between friends. You pick folders to share, send your friend code to the
people you trust, and they do the same. After that you can search everything your friends
share, browse their folders, and download from them.

Only people you have added can connect to you, and every connection is encrypted. Nothing goes
through a central server and there are no accounts to sign up for. When several friends have
the same file, Relvia downloads pieces of it from all of them at once.

Relvia runs on Windows and Linux, and there is an experimental version for Macs. It can also run on a NAS or home server and be controlled from
the desktop app on another computer.

- [Download](#download)
- [Installing](#installing): [Windows](#windows), [Linux](#linux), [NAS or server](#nas-or-server), [macOS](#macos)
- [Getting started](#getting-started)
- [Everyday use](#everyday-use)
- [Connecting to friends](#connecting-to-friends): ports and routers
- [Backups](#back-up-your-identity), [updates](#updates), [logs](#when-something-goes-wrong)
- [Command line](#command-line)

## Download

Get the latest version from the
[releases page](https://github.com/Relvia-Project/relvia/releases/latest).

| You have | Download |
|---|---|
| Windows 10 or 11 | `Relvia-<version>-setup.exe` |
| A Mac with Apple silicon (M1 or newer) and macOS 12 or newer | `Relvia-<version>-arm64.dmg` (experimental, see [macOS](#macos)) |
| Linux, any distribution from about 2022 on | `Relvia-<version>-x86_64.AppImage` |
| Debian 13, or Ubuntu with Qt 6.8 or newer | `relvia-gui_<version>_amd64.deb` and `relvia-daemon_<version>_amd64.deb` |
| Fedora, openSUSE and other RPM systems | the `relvia-daemon` `.rpm` (daemon only; use the AppImage for the app) |
| A NAS with Docker | the image `ghcr.io/relvia-project/relvia:latest` |
| A Debian, Ubuntu or RPM-based server | the `relvia-daemon` `.deb` or `.rpm` for its architecture (amd64, arm64 or 32-bit ARM) |
| Any other Linux server or NAS without Docker | `relvia-daemon_<version>_linux_<arch>.tar.gz` (amd64, arm64 or armv7) |

## How it fits together

Relvia comes in two parts:

- The **daemon** (`relviad`) does the actual work: it keeps your identity and friend list,
  indexes your shared folders, talks to friends and runs downloads. It has no window.
- The **app** is the window you use. It controls a daemon, either the one on the same computer
  or one on a NAS or server.

On a normal desktop install you get both. The first time you open the app, choose **Run Relvia
on this computer**. From then on the app starts the daemon when it opens and stops it when you
quit.

## Installing

### Windows

Run `Relvia-<version>-setup.exe`. It installs for your Windows account and doesn't need
administrator rights. Setup asks what to install:

- **App and daemon**: pick this unless you have a reason not to.
- **App only**: for controlling Relvia on a NAS or another computer. Nothing runs in the
  background on this PC.
- **Daemon only**: Relvia runs in the background at sign-in, with no app. You control it with
  the `relvia` command or from the app on another computer.

If you choose to install for all users (this asks for administrator rights), setup also offers
to **run the daemon as a Windows service**. Relvia then keeps sharing and downloading while
nobody is signed in, and one daemon serves the whole PC. Only the user who installed it may
control it at first; an administrator can add others with `relvia service allow-user NAME`.
Sign out and back in before you open the app.

Windows may show two warnings:

- **"Windows protected your PC"** when you open the installer. The installer isn't signed, so
  Windows can't tell who made it. If you downloaded it from the
  [releases page](https://github.com/Relvia-Project/relvia/releases/latest), click **More info**,
  then **Run anyway**.
- **A Windows Firewall prompt about `relviad.exe`** the first time Relvia runs. That's the part
  of Relvia friends connect to. Click **Allow**, which needs administrator rights. If you cancel,
  Windows blocks incoming connections, and some friends may not be able to reach you.

To avoid the firewall prompt, tick **Allow friends to connect through Windows Firewall** in
setup. If you install only for yourself, it's off by default, and Windows asks for administrator
rights for that one step. If you dismissed the prompt earlier, run setup again with this ticked:
it also removes the block. Uninstalling removes the rule, and asks for administrator rights again
if needed.

Uninstall from **Settings ▸ Apps**. Your identity, friends and settings stay in
`%APPDATA%\Relvia` in case you reinstall.

### Linux

**AppImage** (works on most distributions): download it, make it executable, and run it.

```sh
chmod +x Relvia-*-x86_64.AppImage
./Relvia-*-x86_64.AppImage
```

The AppImage contains both the app and the daemon. It needs glibc 2.35 or newer (Ubuntu 22.04,
Debian 12, Fedora 36 and later). To only control Relvia on a NAS, choose **Connect to a daemon
on another computer** when it first opens. The daemon inside then never runs.

**Debian 13 and recent Ubuntu**: install both packages. The app package needs Qt 6.8, which
Debian 13 has; on older releases such as Ubuntu 24.04, use the AppImage.

```sh
sudo apt install ./relvia-daemon_*_amd64.deb ./relvia-gui_*_amd64.deb
```

Relvia then appears in your applications menu. Opening it starts the daemon for you. If you'd
rather keep the daemon running from login to logout whether the app is open or not, run
`systemctl --user enable --now relviad`. Quitting the app then leaves the daemon running.

**Fedora and other RPM distributions**: there is an `.rpm` for the daemon, but no app package
yet. Install the daemon from the `.rpm` and use the AppImage for the app, or just use the
AppImage on its own.

### NAS or server

The daemon runs headless in Docker (Synology, QNAP, Unraid, TrueNAS and others) or as a systemd
service, on amd64, arm64 and 32-bit ARM. You then pair the desktop app with it and use it as if
it were local. [docs/headless.md](docs/headless.md) walks through it step by step, including
ports, backups and opening downloaded files from your desktop.

### macOS

The Mac version is **experimental**: automated tests check it, but it has hardly been used on real
Macs. Please [report](https://github.com/Relvia-Project/relvia/issues) what doesn't work. It
needs a Mac with Apple silicon (M1 or newer) and macOS 12 or newer.

Open `Relvia-<version>-arm64.dmg` and drag **Relvia** to **Applications**. It contains both the
app and the daemon.

Relvia isn't signed with an Apple developer certificate, so macOS refuses to open it the first
time. If you downloaded it from the
[releases page](https://github.com/Relvia-Project/relvia/releases/latest):

1. Open Relvia from Applications, and close the warning with **Done** (**OK** or **Cancel** on
   older versions). Don't choose **Move to Trash**.
2. Go to **System Settings ▸ Privacy & Security**, scroll down to the message about Relvia, and
   click **Open Anyway**.

Or run this in Terminal instead: `xattr -dr com.apple.quarantine /Applications/Relvia.app`

macOS may then ask whether Relvia may find devices on your local network, accept incoming
connections, and use the folders you share or download to. Allow these, or friends may not reach
you and shared folders may look empty. It can ask again after an update.

What's different from Windows and Linux:

- Relvia can't start by itself when you log in. You can add it under **System Settings ▸
  General ▸ Login Items**.
- If you control a daemon on another computer, the access token is kept in Relvia's settings
  file, which only your account can read, rather than in the Keychain.
- Ports are opened on your router only through UPnP, not NAT-PMP or PCP.

The `relvia` command is in the app: `/Applications/Relvia.app/Contents/MacOS/relvia`.

## Getting started

### 1. Set up

The first time you open Relvia, it asks whether to run Relvia on this computer or to connect to a
daemon on another computer, such as a NAS (see
[docs/headless.md](docs/headless.md#controlling-it-from-the-desktop-app)). If you installed only
the app, it offers only the second.

To run it on this computer, a setup wizard then asks for:

- **Your name**, which friends see next to your files. It can be anything and you can change it
  later.
- **A download folder.** "Share files you download with your friends" is ticked by default, so
  that friends downloading the same files can get pieces from you too. Untick it if you prefer.
- **Folders to share.** You can skip this and add them later under **My Shares**.

It then checks whether friends will be able to reach you (see
[Connecting to friends](#connecting-to-friends)) and shows your friend code.

### 2. Swap friend codes

A friend code is a long line of text starting with `relvia1:`. It holds your public key and
the addresses where friends can reach you. Get yours from **Friends ▸ Copy My Friend Code**
and send it to a friend by chat or email. Ask for theirs, too.

Just after Relvia starts, it may still be finding your internet address, and says so next to the
code: wait a moment before you copy it. Without an address that friends can use, the code
only works for people on your own network, or who have a friend in common with you (that
friend passes their request on).

The code is not a secret, but whoever adds it can see what you share with them, so only add
codes you got from the person directly. To be extra careful, compare fingerprints (like
`RLV-7QK4-M2XD-9HFA`) over the phone. The Add Friend dialog shows the fingerprint of the code
you pasted, and your friend can find theirs under **Friends ▸ My Friend Code**.

### 3. Add each other

Send each other your friend codes, and both add the other's: choose **Friends ▸ Add Friend**
(Ctrl+Shift+A), paste the code, and click **Add Friend**. When both of you do this, you can
often connect even if neither router lets connections in.

If your friend can already reach you, one of you is enough: the other gets a friend request on
the **Friends** tab, and accepting it adds them. Double-click a request to read everything that
came with it. If you reject one, that person can't ask again for a week, and isn't told; adding them
yourself still works. You can turn friend requests off under **Settings ▸ Privacy**, and block
anyone who sends requests you don't want.

If their Relvia can't reach yours (your router doesn't let it in, or the code they used has an
old address), a friend you both have can pass the request on. It then shows "Via" and that
friend's name, and they only do this for people who are their friends too. They can't send
requests in anyone else's name. On their side, the request reads "sent through" that friend.

#### Introduce friends to each other

If two of your friends don't know each other yet, you can introduce them, and nobody has to send
a friend code. Right-click a friend on the **Friends** tab, choose **Introduce To…**, tick the
people you want them to meet, and add a note if you like.

That friend sees who you want them to meet and chooses whom to send a friend request, with a
message of their own. The people you picked hear of it only then, as a normal friend request marked
"Introduced by" and your name, and accept it or not. Until they do, nobody learns their address.
Your Relvia passes the requests on, so all of you need to be online for them to arrive; if someone
isn't, it's tried again later. You can only introduce friends you've been connected to before, and
the friend you introduce needs a version of Relvia that has this feature.

On a server without a window, use `relvia friends introduce` and `relvia friends suggestions`.

### 4. Find and download files

- **Search** looks through the files of all your friends, including those who are offline right
  now; tick **Online only** to hide their files. Results update as you type. Double-click a
  file to download it, or right-click for **Download To…**. Folders whose name matches are
  listed too: right-click one to download everything in it, or double-click to open it in
  **Browse**. With a type or size filter, only folders with such a file are listed, but downloading
  one still adds all of it. A download from a friend who is
  offline starts when they come back online.
  While you aren't searching, the page lists **what's new**: files and folders your friends added
  lately, latest first. The filters work here too. A new folder is one entry; open it to see its
  files. What a friend already shared when you first connected isn't listed. **Settings ▸ General**
  sets how many entries are shown at most (100 unless you change it).
- **Browse** shows one friend's shared folders the way a file manager would. You can download
  single files or whole folders: right-click a folder in the tree on the left to download it, or
  Ctrl+click to pick several first. To narrow a long folder down, click the funnel in the
  **Name** column's header (or press Ctrl+Shift+F) and type part of a name; right-click the
  funnel to clear it. The filter clears when you open another folder.
  Tick **Only copies** to see just the files that exist once, as far as Relvia can see: in **My
  Shares** the ones no friend shares a copy of with you, and for a friend the ones neither you nor
  another friend has. **Help ▸ Statistics** shows how much of yours that is. It isn't a backup
  check: friends may have copies they don't share, and a changed file counts as a different one.
- **Transfers** lists your downloads and what friends are downloading from you, with speed,
  time left and how many friends a file is coming from. Double-click a finished download to open
  it.

Downloads keep going while the window is closed, and pick up where they left off after a
restart or when a friend comes back online.

## Everyday use

**Sharing folders.** Add and remove shared folders on the **My Shares** tab. Each folder can be
shared with all friends or only some of them; friends who aren't allowed never see the folder,
not even its name. Relvia reads each file once to index it (the status bar shows the progress)
and notices new and changed files after that. To check what a friend can see, open **Browse**,
pick **My Shares**, and choose that friend under **Show**. Names that aren't valid UTF-8 (often
old files on a NAS) are listed with the odd characters written as codes, such as `caf%E9.txt`.

**Speed limits.** **Settings ▸ Transfers** sets overall upload and download limits, how many
downloads run at once, and a second set of limits on a weekly schedule (for example, slower
during working hours). You can also limit a single friend from the **Friends** tab.

**Removing a friend** disconnects them at once, stops their uploads and downloads, and forgets
their file list. **Block** also stops them from sending you a friend request again.

**Closing the window** leaves Relvia running in the notification area (the system tray), where
it keeps sharing and downloading and tells you when something happens. To stop it, right-click
the tray icon and choose **Quit Relvia**, or use **File ▸ Quit**. If the app started the
daemon, quitting stops it too, and friends can't download from you until you open Relvia
again. So does connecting to a daemon on another computer from **File ▸ Connect To**. A daemon
started some other way keeps running: a Windows service, a systemd unit, or a daemon on another
computer. **File ▸ Stop Daemon** stops the daemon on this computer without quitting the app,
whoever started it (except the Windows service), until you click **Start Daemon**.
**File ▸ Restart Daemon** restarts whichever daemon the app is connected to, here or on another
computer: it reconnects to friends and opens its port on the router again. Changes to
`config.toml` still need a real restart of `relviad`.

**Settings ▸ General** changes both: closing the window can quit the app, and quitting can
leave the daemon running in the background. It can also start Relvia when you sign in.

**Statistics.** **Help ▸ Statistics** shows how much you have sent, received and relayed between
friends in total, and your highest upload and download speeds. Only you can see them; friends
can't. Relvia keeps totals only, not who downloaded what. It also shows the total size of what
you and your friends share, with identical files counted once. That is calculated from the file
lists on your computer each time you open the window.

**Notifications** tell you when a download finishes or stops because of a problem (such as a full
disk, also if that happened while the app was closed), a friend comes online, someone sends a
friend request or a friend introduces you to someone. Click one to open what it's about.

## Connecting to friends

Relvia uses two ports:

| Port | Protocol | For | Open on your router? |
|---|---|---|---|
| 47530 | UDP | Connections with friends | Ideally, yes |
| 47531 | TCP | The app controlling a daemon on another computer | No. Use a VPN from outside your home network |

Often nothing needs setting up. Relvia asks your router to open port 47530 (UPnP or NAT-PMP),
finds friends on the same network by itself, and when neither side can be reached it tries
to connect through both routers at once. That last trick fails on some routers and mobile
networks. If a friend never connects, forward **UDP port 47530** on your router to the computer
running Relvia.

**Settings ▸ Network** shows whether you can be reached and why not. If your home IP address
changes and you use a dynamic DNS name, add it there so it goes into your friend code.

When two of your friends can't reach each other at all, Relvia can pass their connection through
a third friend. Relaying is on by default, capped at 1 MiB/s, and can be turned off in
**Settings ▸ Network**. The relaying friend can't read the traffic.

Introductions also pass on friend requests: when a friend of yours adds someone else you know,
and can't reach them, your Relvia passes their request on. Turning off introductions in
**Settings ▸ Network** turns this off too, and you can't introduce friends to each other then.

## Back up your identity

Your identity is a key stored on your computer. If you lose it, for example when a disk dies,
every friend has to add you again. Make a backup under **Settings ▸ General ▸ Export Identity**
(or `relvia identity export FILE`). It holds your key, your name, your friends and your blocked
list, protected by a passphrase you choose. **Import Identity** restores it on a new install.

## Updates

Relvia can tell you when a new version comes out. The check is off until you turn it on
(during setup or under **Settings ▸ General ▸ Updates**), because it contacts relvia.drakai.xyz once a day. That site
learns your IP address and Relvia version and nothing else, and nothing is downloaded for you.
**Check Now** in the same place looks right away. When there's a newer version, the main window and
the settings both link to its download page.

To update, install the new version over the old one. Your friends, shares and settings stay.
For Docker, pull the new image and recreate the container.

## When something goes wrong

- **Help ▸ View Log** shows what the daemon is doing. **Settings ▸ Advanced** can
  also make the log more detailed for a while.
- From a terminal, `relvia log -f` follows the log and `relvia status` shows the daemon's state.
- If the daemon crashes, it writes `crash.log` in its log folder. Attach it when you report the
  problem.

Where Relvia keeps its files:

| | Windows | Linux, macOS |
|---|---|---|
| Identity, friends, database | `%APPDATA%\Relvia` | `~/.local/share/relvia` |
| Daemon settings | `%APPDATA%\Relvia\config.toml` | `~/.config/relvia/config.toml` |
| Logs and crash reports | `%LOCALAPPDATA%\Relvia\logs` | `~/.local/state/relvia/logs` |
| Windows service (all of the above) | `%ProgramData%\Relvia` | |

Report problems on the [issue tracker](https://github.com/Relvia-Project/relvia/issues).

## Command line

Everything the app does is also available from the `relvia` command, which comes with the
daemon. This is mostly useful on a NAS or server. A few examples:

```sh
relvia status                  # is the daemon running, and how is it doing
relvia setup                   # the setup wizard, in the terminal
relvia code                    # print your friend code
relvia friends add relvia1:…   # add a friend
relvia shares add ~/Music      # share a folder
relvia search pink floyd       # search friends' files and folders
relvia new                     # what friends added lately
relvia downloads               # list downloads
relvia net                     # can friends reach you?
```

`relvia help` lists every command.

## Building from source

Relvia is a Go daemon and a C++/Qt 6 app. [AGENTS.md](AGENTS.md) explains how to build and test
both, and [gui/README.md](gui/README.md) has the app's build presets. Release packaging is
covered in [packaging/README.md](packaging/README.md).

## License

Copyright (C) 2026 DrakiaXYZ

This program is free software: you can redistribute it and/or modify it under the terms of the
GNU General Public License as published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without
even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
[LICENSE](LICENSE) file for details.
