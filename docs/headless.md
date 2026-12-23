# Running Relvia on a NAS or server

The Relvia daemon (`relviad`) does all the work: it holds your identity, indexes the folders you
share, talks to friends and downloads files. It needs no screen. You control it with the Relvia
desktop app from another computer, or with the `relvia` command-line tool.

This guide covers:

- [Docker](#docker) on a NAS (Synology, QNAP, Unraid, TrueNAS and others)
- [A Linux server with systemd](#linux-with-systemd)
- [Controlling the daemon](#controlling-it-from-the-desktop-app) from the desktop app
- [Ports and reachability](#ports)
- [Backups, updates and logs](#backups)

## Docker

The image has the daemon and the `relvia` tool, for amd64, arm64 and armv7 (32-bit ARM).

1. **Make two folders** on the NAS, owned by the user that owns your files: one for Relvia's own
   data and one for downloads. For example `/volume1/relvia/config` and
   `/volume1/relvia/downloads`. Find that user's numeric IDs with `id` in an SSH session (often
   `1000:1000`, or `1026:100` on Synology).

2. **Start the container.** With Docker Compose, copy
   [packaging/docker/compose.yaml](../packaging/docker/compose.yaml), then change the paths, the
   `user:` line and `TZ` (your time zone, used by the speed limit schedule):

   ```yaml
   services:
     relvia:
       image: ghcr.io/relvia-project/relvia:latest
       container_name: relvia
       restart: unless-stopped
       user: "1000:1000"
       network_mode: host
       environment:
         TZ: Europe/London
       volumes:
         - /volume1/relvia/config:/config
         - /volume1/relvia/downloads:/downloads
         - /volume1/music:/shares/music:ro
   ```

   Then run `docker compose up -d`. Without Compose:

   ```sh
   docker run -d --name relvia --restart unless-stopped --user 1000:1000 --network host \
     -e TZ=Europe/London \
     -v /volume1/relvia/config:/config -v /volume1/relvia/downloads:/downloads \
     -v /volume1/music:/shares/music:ro \
     ghcr.io/relvia-project/relvia:latest
   ```

   Every folder you want to share must be mounted into the container. Mount it read-only (`:ro`)
   unless you want Relvia to be able to change it; sharing only needs to read. Relvia sees the
   folder at the path inside the container, such as `/shares/music`.

3. **Pair the desktop app** (see [below](#controlling-it-from-the-desktop-app)):

   ```sh
   docker exec relvia relvia pair
   ```

   Then add the NAS in the desktop app. The app's setup wizard asks for your name, the download
   folder, folders to share (`/shares/...`), and shows your friend code.

   To set up without the desktop app, use the command line instead:

   ```sh
   docker exec -it relvia relvia setup
   # or, without questions:
   docker exec relvia relvia setup --name "Alex's NAS" --share /shares/music --yes
   ```

**Host networking** (`network_mode: host`) is recommended: Relvia can then open its port on your
router by itself (UPnP / NAT-PMP) and find friends on the same network. If you can't use it,
publish the ports instead (`-p 47530:47530/udp -p 47531:47531/tcp`), and forward UDP port 47530
on your router to the NAS by hand.

The image runs as the user you give it, has no shell, and keeps everything in `/config`:

| Path / variable        | What it is                                                         |
|------------------------|--------------------------------------------------------------------|
| `/config`              | Identity key, database, settings, logs. **Back this up.**          |
| `/downloads`           | The download folder, until you choose another one.                 |
| `TZ`                   | Time zone for the speed limit schedule, e.g. `America/New_York`.   |
| `RELVIA_REMOTE_LISTEN` | Remote control address, `:47531`. Set it empty to use the saved setting instead (`relvia remote enable` / `disable`; off by default). |
| `RELVIA_PEER_LISTEN`   | Address for friend connections, `:47530` (UDP) by default.         |

## Linux with systemd

Install the `relvia-daemon` package (`.deb` or `.rpm`), or unpack the static tarball for your
architecture and copy `relviad` and `relvia` to `/usr/bin`. The package also installs two
systemd units, but enables neither. Choose one:

**As yourself** (simplest on a desktop or a server you log in to):

```sh
systemctl --user enable --now relviad
loginctl enable-linger "$USER"     # keep it running when you're logged out
relvia setup
```

Data goes to `~/.local/share/relvia`, settings to `~/.config/relvia`.

**As a system service**, running as the `relvia` user with its data in `/var/lib/relvia`:

```sh
sudo systemctl enable --now relviad
sudo -u relvia relvia --home /var/lib/relvia setup
sudo -u relvia relvia --home /var/lib/relvia remote enable
sudo -u relvia relvia --home /var/lib/relvia pair
```

Give the `relvia` user read access to the folders you share (for example by adding it to a group
that can read them: `sudo usermod -aG media relvia`), and write access to the download folder.

## Controlling it from the desktop app

The desktop app (Windows or Linux) controls a daemon on another computer over an encrypted,
pinned connection. Pairing is done once per app:

1. On the NAS, create a one-time pairing code (valid for 10 minutes):
   `relvia pair` (or `docker exec relvia relvia pair`).
2. In the desktop app, choose **File ▸ Connect To ▸ Add Remote Daemon**, and enter the NAS's
   address, port `47531`, and the code. On first run, the welcome window offers the same.

The app remembers the NAS. **File ▸ Connect To** switches between it and any other daemon.
Paired apps are listed by `relvia controllers list`, and `relvia controllers revoke ID` disconnects
one for good.

**Opening downloaded files on your computer:** the files are on the NAS, so the app needs to know
where you can reach them. If you mount the NAS's share on your computer (for example
`\\nas\downloads` or `/mnt/nas/downloads`), add a path mapping in **File ▸ Manage Connections ▸
Path Mappings**, from `/downloads` to that folder. Open and Show in Folder then work as they do
for local files.

**Remote control from outside your home network:** it works, since it's the same encrypted
connection, but don't forward port 47531 on your router. Use a VPN instead
(WireGuard, Tailscale, or your router's VPN), and connect to the NAS's VPN address.

## Ports

| Port      | Protocol | Used for                                 | Open to the internet?           |
|-----------|----------|------------------------------------------|---------------------------------|
| **47530** | UDP      | Connections with friends                 | Yes, ideally (see below)        |
| **47531** | TCP      | Remote control by the Relvia desktop app | No: local network or VPN only   |

Relvia works without opening anything: when neither side can be reached, it tries to connect
through both routers at once (hole punching). That fails behind some routers and mobile
networks, so if you can, let friends reach port 47530:

- With host networking, Relvia asks your router to open the port itself (UPnP / NAT-PMP). Check
  whether it worked with `relvia net` or in the app under **Settings ▸ Network**.
- Otherwise, forward **UDP 47530** on your router to the NAS.

`relvia net` explains how reachable you are, and why. When a friend outside your network is
online, `relvia net check` asks them to test your port.

A NAS that is always on and reachable makes a good **relay**: when two of your friends can't
connect to each other at all (for example both behind carrier-grade NAT), Relvia can pass their
connection through it. Their traffic stays encrypted between them; the NAS only sees how much
passes. Relaying is on by default, and is capped (1 MiB/s by default, for everything relayed
together). To raise the cap, or to turn relaying off:

```sh
relvia net set --relay-limit 2MiB/s
relvia net set --relay off
```

`relvia net` then lists the connections it relays now.

## Backups

Your identity is a key in the config folder. If you lose it, your friends have to add you
again. Back it up with:

```sh
relvia identity export relvia-identity.txt   # asks for a passphrase
```

The backup holds your key, name, friends and blocked list. `relvia identity import FILE` restores
it on a new install, as does **Settings ▸ General ▸ Import Identity** in the app. Backing up the
whole config folder (`/config` in Docker) also works; stop the daemon first.

## Updates

Relvia can tell you when a new version is out. It's off until you turn it on, because it asks
relvia.drakai.xyz once a day (that site learns your IP address and Relvia version, nothing
else; nothing is downloaded):

```sh
relvia update on      # or answer yes in relvia setup, or set [update] check = true
relvia update         # what it found
relvia update check   # check now
```

In Docker, run them as `docker exec relvia relvia update on`. With the check on, `relvia status`
mentions a new version and how to get it.

- **Docker:** `docker compose pull && docker compose up -d` (or pull the image again and recreate
  the container). Your data stays in `/config`.
- **Packages:** install the new package, then `systemctl --user restart relviad` or
  `sudo systemctl restart relviad`.

## Logs

- `relvia log` shows the daemon's last lines, `relvia log -f` follows them, and
  `relvia log level debug` makes them more detailed until you set `info` again.
- **Docker:** `docker logs relvia`. Log files are also in `/config/logs`.
- **systemd:** `journalctl --user -u relviad` or `journalctl -u relviad`.
- In the app: **Help ▸ View Log**.
- Files and folders whose names aren't valid UTF-8 (often old files on a NAS) are logged with
  their path when a share is scanned, once each time the daemon runs. Friends see those names
  with codes in them, such as `caf%E9.txt`, until you rename them.
- If the daemon crashes, its crash report is in `crash.log` in the log folder (moved to
  `crash.previous.log` when it starts again, which the log then mentions). Include it when you
  report the problem.
