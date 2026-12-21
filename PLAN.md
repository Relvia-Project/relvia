# Relvia — Implementation Plan

Relvia is a friend-to-friend (F2F) file sharing application for small, trusted groups. It takes
the file-transfer side of RetroShare (trusted friends, encrypted links, browse and search friends'
shares, multi-source downloads) and leaves out chat, forums and the rest.

This document covers architecture, technology choices, protocol design, and a phased build order.
Sections marked **(added)** are features beyond the original brief that a usable app of this kind
needs.

---

## 1. Goals and non-goals

**Goals**
- Encrypted, mutually authenticated connections between friends only. Strangers get nothing.
- Friend codes: a copy-pasteable string carrying identity (public key) and how to reach the
  owner (addresses).
- Add and remove friends; removal revokes access immediately.
- Multi-threaded indexing and chunk hashing of shared folders, cached so restarts are cheap.
- Fuzzy filename search across every friend's shares.
- Multi-source downloads: identical files (same content hash) on several friends download from all
  of them at once.
- Split design: a headless **daemon** that does all the work and a native **desktop GUI** that
  controls it.
- **Remote control**: the daemon can run headless on another machine (e.g. a NAS) and be
  controlled securely from a desktop GUI over the network. The GUI can map remote paths to local
  mount points to open and browse files.
- **GUI-only installs**: the GUI can be installed and used on its own, with no daemon installed
  or running on that machine, purely as a controller for remote daemons.
- Windows and Linux are both first-class platforms. The daemon also targets common NAS
  platforms (Linux amd64/arm64, Docker).

**Non-goals (for v1)**
- Chat, forums, channels, mail, or any other social feature.
- Anonymous routing or friends-of-friends file search (RetroShare's "turtle" routing). This could be
  added later, but it makes privacy reasoning much harder.
- Public/open networks, trackers, or DHT discovery of strangers.
- Mobile clients and macOS. The design does not rule out macOS, but it won't be tested.

---

## 2. Technology choices

### Daemon: Go
Go fits this problem well. Syncthing, written in Go, has already solved most of the same
problems (key-pinned TLS, block hashing, QUIC, NAT traversal, large-tree indexing). Building
without cgo produces one static binary per OS/architecture, so the daemon runs on almost any NAS
(Synology, QNAP, TrueNAS, Unraid, plain Linux) as well as Windows and Linux desktops. Hashing
is about 10–30% slower than in Rust, but disk throughput is the bottleneck in practice. Tests
run with `-race` to make up for the weaker compile-time concurrency checks.

| Concern | Choice | Why |
|---|---|---|
| Toolchain | Go 1.26+ (required by current `golang.org/x/sys`), **`CGO_ENABLED=0`** | Trivial cross-compilation (windows/amd64, linux/amd64, linux/arm64, linux/arm). |
| Transport | **QUIC** via `quic-go` (TLS 1.3 from `crypto/tls`) | Encryption and authentication built in. Many independent streams over one connection suit parallel chunk requests with no head-of-line blocking. Runs over UDP, so NAT hole punching is possible (with TCP that is much harder). Mature; used by Syncthing and Caddy. |
| Identity | Ed25519 (`crypto/ed25519`), self-signed X.509 cert per identity (`crypto/x509`) | Standard library only. The public key *is* the identity. TLS certs are just a carrier for it, and a custom `VerifyPeerCertificate` pins peer keys (the same model as Syncthing). |
| Hashing | `github.com/zeebo/blake3` | BLAKE3 with SIMD assembly. Fast, and safe to use for content addressing. |
| Parallel hashing | Goroutine worker pools, one pool per volume with its own concurrency limit | Uses every core on SSDs without thrashing spinning disks. |
| Storage | SQLite via `modernc.org/sqlite` (pure Go, WAL mode) | Index cache, friend list, friends' file lists, download state. No C compiler needed, so cross-compilation stays trivial. |
| Search index | In-memory token index + `github.com/blevesearch/vellum` FST (prefix and Levenshtein automata) | Fast fuzzy search over hundreds of thousands of names. |
| FS watching | `github.com/fsnotify/fsnotify` | Picks up changes to shares incrementally. A periodic rescan backs it up (network drives and NAS volumes often miss events). |
| Port mapping | `github.com/huin/goupnp` (UPnP-IGD), NAT-PMP/PCP client | Opens the listen port automatically on home routers. |
| Wire encoding | Protobuf via `google.golang.org/protobuf` | Friends will run mixed versions, and protobuf lets old and new clients talk to each other without breaking. |
| Compression | `github.com/klauspost/compress/zstd` | File-list transfers. |
| Rate limiting | `golang.org/x/time/rate` token buckets | Global and per-friend bandwidth caps. |
| Config | TOML (`github.com/BurntSushi/toml` or `pelletier/go-toml/v2`) | Human-editable, which matters for headless NAS setup. |
| Logging | `log/slog` + rotating file writer (`lumberjack`) | Structured logs; the GUI can show a log tail. |
| Windows service | `golang.org/x/sys/windows/svc` | Optional run-as-service on Windows. |

### Frontend: C++20 + Qt 6 Widgets
The requirement is that it looks like a *proper desktop application*. That rules out
Electron, Tauri and other webview shells. The candidates were:

- **Qt 6 Widgets (chosen).** Real native widgets: the `windows11` style on Windows (Qt 6.7+) and
  Breeze/Fusion following the system theme on Linux. It has a mature Model/View framework, which
  is exactly what large sortable tables (search results, transfers, file trees) need. System tray,
  notifications and dark mode (Qt 6.5+ `colorScheme`) are built in. `QLocalSocket` speaks Windows
  named pipes and Unix domain sockets natively, which is the daemon IPC channel. LGPL, so
  dynamically linked distribution is fine.
- Qt Quick/QML: more flexible visually, but tends toward "custom app look", and its table
  and tree support is weaker than Widgets.
- Avalonia, Slint, egui, iced: these draw their own widgets, so they don't look native on either
  OS, and their data-heavy table and tree views are less mature.

The build uses CMake. **Minimum Qt 6.8** (LTS; Debian 13 ships 6.8.2, verified in CI). Development
happens on Qt 6.12 with the Qt MinGW kit on Windows; nothing newer than 6.8 may be used.

### Daemon ↔ GUI control API
**JSON-RPC 2.0, newline-delimited.** It uses the same protocol on two transports:

1. **Local**: for a GUI on the same machine.
   - Windows: named pipe `\\.\pipe\relvia-<username>`, with its ACL restricted to the current
     user.
   - Linux: `$XDG_RUNTIME_DIR/relvia/daemon.sock`, mode `0600`.
   - Needs no further authentication. Being able to open the socket proves you are that user.
   - A daemon running as a Windows service listens on `\\.\pipe\relvia` instead,
     open to the members of a local group (§2b).
2. **Remote**: for a GUI on another machine, e.g. a desktop controlling a NAS. See §2a. TCP
   with TLS 1.3, off by default, on a configurable port (default 47531).

- Request/response for commands. Server-pushed notifications for events such as transfer progress,
  friend status and hashing progress. The GUI subscribes to topics so it doesn't drown in
  progress spam; progress is batched at about 4 Hz, which also keeps remote links light.
- It is human-debuggable, and the `relvia` CLI drives the daemon over the same API for scripting,
  headless setup and testing.
- GUIs and daemons are updated separately, so the API is versioned: additions are announced
  as features in `daemon.status`, and only breaking changes bump `apiVersion`, which clients
  check. The rules are in [AGENTS.md](AGENTS.md).
- **Design rule:** the API never assumes the GUI and daemon share a filesystem. Every path in the
  API is a *daemon-side* path. Folder pickers browse the daemon's filesystem through the API,
  and the GUI translates paths to local ones only through path mappings (§9a).

### 2a. Remote control (headless daemon, e.g. on a NAS)
- **Enabling it:** `relvia remote enable [--listen 0.0.0.0:47531]` or the config file. Disabled
  by default; the daemon logs a warning if it listens on a non-private address.
- **Pairing (no passwords on the wire):**
  1. On the daemon host, run `relvia pair`, or use a GUI that is already paired or local. It
     prints a short one-time **pairing code** (e.g. `7KQ2-MD4X-9HFA`), valid for 10 minutes and
     single use.
  2. In the desktop GUI choose *Connect to remote daemon* and enter host, port and pairing code.
  3. The daemon presents a long-lived self-signed **control certificate** (ECDSA P-256, separate
     from its friend identity). The GUI opens TLS without CA checks and takes the certificate's
     SHA-256 fingerprint. **Both sides** prove they know the pairing code with
     HMAC-SHA256(code, label ‖ fingerprint), using different labels for each direction
     (`relvia-pair-v1/controller\0`, `relvia-pair-v1/daemon\0`). A man-in-the-middle presents
     a different certificate, so the controller's proof doesn't verify at the daemon, and it
     can't forge the daemon's proof for the fingerprint the GUI saw. The code carries 60 bits of
     entropy, is single use, expires after 10 minutes, and is not sent in the clear, so guessing
     isn't practical.
  4. The daemon then issues the GUI a random 256-bit **controller token** and stores only its
     SHA-256 in its **authorized controllers** list. The GUI saves the token and pins the
     daemon's certificate fingerprint. Later connections check the pin first, then send the
     token with `auth.login`. Friends and controllers are separate trust lists on separate
     ports. **Friends can never use the control API, and controllers are never peers.**
  - *Why tokens rather than a controller keypair with mutual TLS:* Qt has no portable API for
    generating keys, signing or TLS exporters, and Windows' Schannel can't use Ed25519. Since
    the daemon is authenticated by the pin before the token is sent, a bearer token is as
    strong here and keeps the GUI free of extra crypto libraries.
  - Until a session logs in, only `pair.prove` and `auth.login` are allowed, and it is dropped
    after 60 seconds. Five failed pairing proofs invalidate every outstanding code; failed
    logins are limited to 10 per address per 5 minutes, with a 1 s delay on each failure.
- **Management:** the daemon lists paired controllers (name, last seen, address). Any controller
  can be revoked from the GUI or with `relvia controllers revoke <id>`. Revoking one cuts its
  connection immediately.
- **Fully headless operation:** the daemon needs no GUI ever. First-run setup (display name,
  shares, ports, limits) can be done with the CLI, the config file, or from a paired GUI.
- **Access from outside the LAN:** supported (it's just TLS + pinned keys), but the docs
  recommend a VPN (WireGuard / Tailscale) over exposing the control port to the internet.
- **(later, optional) Fetch to this computer:** stream a completed file from the remote
  daemon to the GUI machine over the control connection, for when no mount is available.

### 2b. Windows service
For a PC that should share and download while nobody is signed in, or one used by several
Windows accounts. One daemon serves the whole machine. It replaces the per-user daemon and does
not run beside it. The code is in `daemon/internal/winsvc`.

- **Installing:** the installer's *Run the daemon as a Windows service* task, or
  `relvia service install [--user NAME | --session-user] [--daemon PATH]` from an elevated
  prompt, and `relvia service uninstall`. The console tool does this, not `relviad`: release
  builds of `relviad` are GUI-subsystem programs (so starting one at sign-in opens no
  console), which print nothing to a prompt. The service is named `Relvia` and runs
  `relviad service run`, by default the `relviad.exe` next to `relvia.exe`. It runs as its
  virtual account `NT SERVICE\Relvia`, never LocalSystem, starts automatically (delayed), and
  is restarted by the service manager if it fails. Install on an installed service (an
  upgrade) updates it and restarts it, and leaves the group's members alone.
  `relvia service start|stop|status` start it, stop it and wait, or report its state (exit
  status 1 when it isn't installed; any user may ask). Uninstalling removes the service and
  the group but keeps the data folder, which holds the identity.
- **Its program:** the service runs whatever is at its path, with what all its users share, so
  install refuses a `relviad.exe`, or a folder holding it, that Everyone, Authenticated Users,
  Users or INTERACTIVE may change, replace or add files to (a folder created directly in
  `C:\` is like that). Program Files isn't.
- **The installer:** it offers the service task only when installing for everyone (with
  administrator rights, into Program Files). With the task chosen it runs
  `relvia service install --session-user`: setup elevated with another account's password
  runs as that account, but the user signed in to the session is the one installing. It stops
  the service before replacing files on an upgrade, and install restarts it; an upgrade that
  leaves the task out removes the service. With the service it adds no Run entry for the
  daemon and doesn't start one. Uninstalling runs `relvia service uninstall`. The user can use
  the service only from their next sign-in, so after a new install the finished page says so
  and doesn't offer *Open Relvia*. The GUI, if opened anyway, sees the account in the group
  (`NetUserGetLocalGroups`) and asks for a new sign-in instead of an administrator.
- **Folders:** config, data and logs are in `%ProgramData%\Relvia` (the daemon's `--home`).
  Only SYSTEM, Administrators and the service can use what is in it. Members of the group may
  list the folder itself, to reach `%ProgramData%\Relvia\Downloads`, the download folder
  until another is chosen, which they may read and change. `relviad service run` refuses to
  start unless the group and the home folder exist. A home folder it created itself would
  inherit ProgramData's permissions, which let every user read it. Started from a console
  instead of by the service manager, it runs in the foreground as the current user, for
  trying it out.
- **Why a virtual account:** whoever controls the daemon acts with the service account's file
  access, because shares, the folder picker (`fs.*`) and the download folder all go through
  it. A virtual account starts with almost no access. The administrator grants it the folders
  it should share or download into. Under LocalSystem, any controller could share or browse
  the whole disk. Mapped drive letters belong to a user's logon session and aren't visible to
  the service. Network shares are reached by UNC path, as the computer account.
- **Who may control it:** the members of a local group, `Relvia Users`, which install
  creates. **Install adds only the installing user** (or `--user`), so after installation
  nobody else has access. If the group exists already, from an earlier install, its members
  are kept. An administrator adds more users with Windows' own tools
  (`net localgroup "Relvia Users" <user> /add`, Computer Management) or with
  `relvia service allow-user|deny-user <user>`, a thin wrapper around the same thing.
  `relvia service users` lists them.
- **The pipe:** `\\.\pipe\relvia`, with the ACL
  `D:P(D;;GA;;;NU)(A;;GA;;;<service SID>)(A;;GA;;;SY)(A;;GA;;;<Relvia Users SID>)`. Network
  logons stay denied. Administrators aren't granted access. Under UAC, a non-elevated
  administrator's Administrators SID is deny-only, so granting it wouldn't help; an
  administrator who wants access adds themselves to the group. The daemon creates the pipe
  as its first instance, so listening fails if another program already holds the name. If
  the group is missing, the daemon doesn't start rather than fall back to a wider ACL.
- **Why a group, not a user list in Relvia's config:** membership lives in one place and is
  managed and revoked with standard tools. The daemon never has to rebuild the pipe's
  security descriptor (go-winio sets it when the listener is created). And no config file
  grants access when edited. The cost: Windows reads group membership at sign-in, so a newly
  added user must sign out and in again. Removing a user doesn't close connections they
  already have open.
- **Clients check the server:** on the service pipe, the GUI and CLI accept a server
  process running as themselves, or a pipe owned by the service SID (`S-1-5-80-…`, derived
  from the SHA-1 of the upper-case service name, `winsvc.ServiceSID`). The service sets
  itself as the pipe's owner, and a client may read the owner with the access it opened the
  pipe with. Clients can't check the service's process instead, as they do for their own
  daemon: Windows doesn't let other users open the service's token. Only an administrator
  can create an object owned by another account, so another user who creates
  `\\.\pipe\relvia` while the service is stopped can't pose as it.
- **Finding it:** with no endpoint or `--home` chosen, the CLI tries the per-user pipe, then
  the service pipe. If the service pipe refuses it, the CLI says that the group doesn't
  include the user, how an administrator adds them, and that they must sign out and in
  again. The GUI's *This computer* profile does the same (`DaemonClient`), and shows the
  refusal as a problem it doesn't retry by itself, since a new member must sign in again
  first. While the service is installed, running or not, the GUI never launches a daemon of
  its own: that would be a second identity, and the service starts only a little after
  Windows does. Any user may ask the service manager whether the service exists.
  `daemon.status` reports `service` (an additive field, false when absent), and
  `daemon.shutdown` is then refused, because the service manager starts and stops the
  service. The GUI then ignores, and disables, *stop the daemon on this computer when I quit
  Relvia*.
- **Shared trust:** every member controls the same daemon with the same rights. Members see
  and cancel each other's downloads, change shares, pair and revoke remote controllers, and
  can export the identity. The daemon logs the Windows user of each local session once it has
  sent its first message. Clients connect at the identification impersonation level, and the
  daemon reads the user from the client's token with `ImpersonateNamedPipeClient`. Restricting
  some methods to administrators can be built on this later.

---

## 3. Repository layout

`daemon/` is the Go module (`relviad`, the `relvia` CLI, and the internal packages), `gui/` the
Qt project, `packaging/` and `scripts/` the installers and CI steps. The current map, build and
test commands and working rules are in [AGENTS.md](AGENTS.md).

---

## 4. Identity, trust and friend codes

### Identity
- On first run the daemon generates an Ed25519 keypair. This is the node's permanent identity.
- **Peer ID** = BLAKE3(public key), shown as a short fingerprint, e.g. `RLV-7QK4-M2XD-9HFA`, for
  checking out of band ("read me your fingerprint").
- The private key is stored in the data directory with restrictive permissions (0600 on Linux,
  user-only ACL on Windows). **(added)** It can be exported and imported for backup or migration,
  optionally protected with a passphrase.
- Display name: user-chosen, informational only, never used for trust decisions.

### Friend code
```
relvia1:<base32 (Crockford, lowercase) of a protobuf FriendCode>
FriendCode {
  version, public_key (32B), display_name,
  addresses: [ "203.0.113.5:47530", "[2001:db8::5]:47530", "myhost.ddns.net:47530" ],
  created_at,
  signature (Ed25519 over all of the above)
}
```
- Holds the public key **and** connection hints: several addresses, IPv4, IPv6, and
  **(added)** DNS hostnames for dynamic-IP users with DDNS.
- The code is signed, so typos and truncation are caught and the addresses provably come from the key
  holder. Expected length is about 150–250 characters, so it fits in any chat app.
- The code is **not secret**. Trust comes from receiving it through a channel you trust (e.g. a
  message from your friend). The UI says so and shows the fingerprint for optional verification.
- The UI builds codes automatically from detected local, UPnP-mapped and observed-external
  addresses. The user can add manual addresses or a hostname.

### Trust model
- A connection is accepted only if the peer's public key is in the trust store (both directions).
- **Mutual add** is the baseline: each side adds the other's code.
- **(added) Friend requests:** if A adds B's code and connects, B (if the setting allows it)
  sees a pending request showing A's name and fingerprint and can accept with one click. Then the
  code only has to travel one way. Default on, with rate limiting. B can turn it off or block a
  key so its requests are silently dropped.
  **(added)** New keys cost nothing, so the pending list is bounded and cleans itself up: at
  most 100 requests, and at most 3 from one network (/24 for IPv4, /64 for IPv6; loopback,
  private and link-local addresses are exempt, so a household isn't limited). When the list is
  full, the request that has waited longest since its last refresh makes room. A request that
  hasn't been refreshed for 4 weeks expires. Someone who really added B retries every minute,
  which keeps their request fresh. Dropped requests are logged at Info, and Reject All clears
  the list.
- **Remove friend:** delete the key from the trust store, close any live connection immediately,
  cancel queued uploads to them, drop them as a source from active downloads, and purge their
  cached file list. Their future handshakes fail. **(added)** "Block" also keeps the key on a
  deny list so it can't come back as a friend request.
- **(added) Per-friend share permissions:** each shared folder is visible to "all friends" or to
  a chosen set. Enforced on the server side. Friends never see folders they can't access, not even
  as names.

---

## 5. Networking

### Transport
- One UDP listen port (default 47530, configurable) hosting a `quic-go` listener/transport, used for both
  outgoing and incoming connections. Using the same socket for both is what makes hole punching
  work.
- TLS 1.3, client and server certificates both required, and a custom `VerifyPeerCertificate` hook that
  accepts exactly the self-signed certs whose key is in the trust store (plus pending requests, if
  enabled; those are restricted to a "request" handshake only).
- ALPN `relvia/1` for protocol versioning. The `Hello` message carries a feature list, so new
  capabilities can be negotiated without bumping ALPN.
- `Hello.protocol_version` (1) goes up only for a change older peers can't follow. A peer
  refuses a Hello with a newer version than its own (close code 6), and both sides show which
  one needs updating. `Hello.client_version` is the software version, for display: `version`
  in `friends.list` while the friend is online, the friend's status tooltip, `relvia friends`.
- If both sides connect at once, keep the connection dialed by the peer with the higher Peer ID.

### Streams on one connection
- **Control stream** (one, bidirectional, long-lived): length-prefixed protobuf messages for hello,
  address updates, file-list sync, availability ("have") updates, pings, and introductions.
- **Data streams** (one per chunk request, bidirectional): request header out, raw chunk bytes
  back. QUIC flow control and per-stream cancellation handle backpressure and aborts for free.

### Reachability and NAT traversal
This is the hardest real-world problem for F2F apps and gets its own phase. Approaches in order
of preference:

1. **Direct**: public IP, IPv6, a manually forwarded port, or the same LAN.
2. **(added) Automatic port mapping**: UPnP-IGD, then NAT-PMP/PCP on startup. The mapping is
   renewed and the external address reported in the GUI.
3. **(added) LAN discovery**: friends on the same network find each other via a UDP multicast
   beacon carrying only a key hash, so no strangers learn anything useful.
4. **(added) Address gossip**: connected friends tell each other "this is the address I see you
   at" (a cheap STUN equivalent) and push `AddressUpdate`s when their IP changes. A friend code
   only needs to work once; after that, addresses update automatically.
   **(added, Phase 6b) STUN**: public STUN servers are asked the same question from the peer
   socket, so the external address and NAT type are known before any friend is online.
5. **(added) Introductions through a mutual friend**: if A can't reach C but both are connected to
   B, A asks B to introduce. B forwards A's addresses to C. C (which must already trust A)
   decides whether to reply, and both sides send simultaneous QUIC handshakes to each other (UDP
   hole punch). C controls whether its address is exposed; B never tells anyone anything the
   target didn't agree to.
6. **(added, Phase 6c) Relay through a mutual friend**: for symmetric NAT or CGNAT, where hole
   punching fails. B relays an opaque stream. The A↔C session is still end-to-end encrypted (a
   QUIC connection, with its own TLS, inside the relayed stream), so B learns nothing about the
   content. Opt-in per user, bandwidth-capped.

Reconnect logic: exponential backoff per friend address, with backoff reset when the network
changes (new local address, wake from sleep) and when we learn a new address via gossip.

---

## 6. Indexing and hashing

### Content addressing
- **Chunk size: 1 MiB** (fixed, recorded in the protocol so it can change later).
- Each chunk gets a BLAKE3 hash. The **file root hash** = BLAKE3(size ‖ concatenated chunk
  hashes). Files are identified by `(root_hash, size)`. Two friends with byte-identical files share
  an ID whatever the filename, which is what makes multi-source work.
- Downloaders fetch the chunk-hash list from any source and check it against the root hash, so a
  malicious peer can't send a bad list. Every chunk is checked on arrival.
- Hash-list overhead is 32 bytes per MiB (~1.6 MB for a 50 GB file). Acceptable.

### Scanner pipeline
1. **Walk** shared roots (`filepath.WalkDir`). Symlinks are not followed by default (prevents loops
   and escaping the share). Configurable ignore patterns; hidden, system and temporary files are
   skipped by default, as are Relvia's own `.part` files.
2. **Diff** against the SQLite cache by (path, size, mtime, file ID/inode). Unchanged files keep
   their cached hashes, so restarts only touch what changed.
3. **Hash** changed or new files on per-volume goroutine worker pools:
   - Parallelism across files, plus chunk-level parallelism *within* large files (memory-mapped
     reads or positioned reads with large buffers).
   - **Per-volume concurrency limits**: SSDs get N threads; spinning disks or network drives
     get 1–2 to avoid seek thrashing. Detected where possible, overridable per share.
   - Low-priority I/O and CPU (background priority on Windows, `ioprio`/nice on Linux) so hashing
     doesn't make the machine sluggish. Pausable.
   - A file that changes while being hashed (mtime/size changed between start and end) is requeued.
4. **Publish**: each finished file is committed to the DB and the local file list's revision
   counter goes up, so friends receive deltas.
5. **Watch**: `fsnotify` events are debounced and fed back into steps 2–4. A full rescan runs
   periodically (default every 6 h) as a safety net, since FS watchers miss events on network
   drives and during overflows.

Progress (files/bytes hashed, throughput, ETA) is streamed to the GUI.

Files are shared only after they're fully hashed. A partially hashed file is not visible.

---

## 7. File lists, browsing and search

### File list sync
Small groups make it practical for every node to keep a **local copy of each friend's file
list** (names, directory structure, sizes, mtimes, root hashes; no chunk hashes). That brings:
- Instant search with no network round trips, and richer fuzzy matching than a query protocol
  would allow.
- **(added) Browsing** a friend's share as a folder tree, including while they're offline
  (download is only available while they're online).
- Sync is **incremental**: each node keeps a revision number. On connect, a peer asks "changes
  since rev N" and gets a zstd-compressed delta, or a full snapshot if N is too old.
  **(added)** The revision a friend sees is that of the folders they can see (the latest
  change in those shares), and a node tells a friend about changes only when that, or the
  set of folders, moved since it last told them or served them. So friends learn nothing,
  not even timing, about changes in folders they can't see, and don't fetch empty deltas.
- Lists are filtered per friend by share permissions before sending.
- **(added)** A node can browse its own list (`shares.browse`): all of its shares, or only
  those one friend can see, read from the same index rows that list is served from. So the
  user can check what they share, and what a given friend gets, without asking them.
- **(added)** A node sends at most four lists at once, one per friend. A request beyond that
  gets `FileListBusy {retry_after_ms}` (also while the node is still starting up); the
  requester shows the list as syncing and asks again then, without counting it as a failure.

### Fuzzy search
Goal: `The Avengers` matches `The.Avengers.2012.1080p.mkv`; `avngers` still finds it.

1. **Normalize** names and queries: Unicode NFKC, case-fold, strip diacritics, and turn
   separators (`. _ - [ ] ( )`) into spaces.
2. **Tokenize**: split on spaces, at letter↔digit boundaries (`S01E02` → `s 01 e 02`, but
   keep the original token too) and at camelCase boundaries.
3. **Index**: an in-memory inverted index token → file IDs across all friends' lists (plus our
   own, optionally), with the token dictionary in a `vellum` FST for fast prefix and Levenshtein queries.
4. **Match**: each query token must match some name token by exact, prefix, or typo-tolerant
   match (edit distance 1 for tokens ≥ 5 chars, 2 for ≥ 9).
5. **Rank**: exact > prefix > typo; bonus for query tokens appearing in order and next to each
   other; bonus for matches in the filename over the parent directory path; small penalty
   for many extra tokens.
6. **Group** results by `(root_hash, size)`. One result row shows the number of sources
   ("3 friends"), the best filename, and the alternate names. This is the main multi-source
   entry point.
7. **(added) Filters**: file type (video/audio/archive/image/document by extension), size range,
   friend, online-only.

The index is rebuilt incrementally as friends' lists change. Hundreds of thousands of entries
fit comfortably in memory.

---

## 8. Transfers

### Download lifecycle
1. User chooses a search result or browsed file/folder → daemon creates a download job keyed by
   `(root_hash, size)` and its target path.
2. **Source discovery**: every connected friend whose file list contains that hash is a
   candidate. **(added)** Friends with a *partial* copy (they're downloading it too) also act as
   sources for the chunks they've verified. Availability bitfields are exchanged via `HaveMap`
   and `HaveUpdate` messages. This helps a lot when several friends all grab the same file from one
   person.
3. **Hash list**: fetched from the first responsive source and checked against the root hash.
4. **Part file**: `<download dir>/.relvia-incomplete/<root>.part`, preallocated sparse. The
   verified-chunk bitfield is persisted in SQLite (flushed periodically and on shutdown), so
   downloads **resume** after restarts or crashes.
5. **Scheduling** (per download):
   - Each source has an **adaptive pipeline** of outstanding chunk requests, sized from measured
     throughput × RTT (min 2, max ~32 chunks). Fast sources get more chunks, so total speed
     approaches the sum of all sources' upload capacity.
   - Chunk selection: rarest-first among available sources (matters when partial sources exist),
     otherwise in roughly increasing order for disk locality. A **(added)** "sequential" option
     allows preview or streaming of media while it downloads.
   - **Slow-source protection**: if a request takes far longer than that source's average, the
     chunk is also requested from a faster source, and whichever arrives second is cancelled.
   - **Endgame**: when the remaining chunks ≤ the number of sources, duplicate requests and cancel
     losers.
6. **Verification**: each chunk is hashed on arrival. A mismatch throws it away and records a strike against
   that source. Repeated strikes drop the source for that file and flag it in the UI.
7. **Completion**: verify the root and move to the final path (resolving name collisions). The
   per-chunk hashes are already known, so the file is inserted straight into the local index
   without being re-read.
8. **(added) Sharing downloads**: the download folder is always an ordinary share, indexed
   like any other, so finished downloads are known and friends' copies of them show as
   already had in Browse and Search. Sharing only decides who can see it. First-run setup
   shows a checkbox, **pre-ticked**: *"Share files you download with your friends
   (recommended)"*. Ticked, the share is visible to all friends; unticked, to nobody. Either
   way it stays editable like any other share, and turning sharing off later only makes it
   visible to nobody (it is not removed). When shared, anything that lands in the download
   folder is shared, whether Relvia downloaded it or not; files the user doesn't want shared
   can be moved out of the folder.

### Folder downloads
Downloading a folder from browse creates one job per file, keeping the relative structure
under a parent job, so the GUI can show and control it as a group.

### Upload side
- Requests are served only by `root_hash` lookup in our *own* index, filtered by that friend's
  permissions. Peers never supply paths, so path traversal is impossible.
- **(added) Upload slots and fairness**: global max concurrent upload streams; round-robin
  across friends so one heavy downloader can't starve the others.
- File handles are cached (LRU). Reads use positioned I/O on a blocking pool.
- Before serving a file, check its size and mtime; if changed, re-hash it and don't serve stale
  data.

### (added) Queue and limits
- Max active downloads; the rest wait in a queue. Pause, resume, priority up/down, cancel (with
  or without deleting the part file).
- Global and per-friend upload/download rate limits, plus **(added)** an optional alternate
  ("scheduled") limit set for given hours.
- Disk-space check before starting and while running; pause with an error if the disk is full.

### (added) Cross-platform filename safety
Files can move between Linux and Windows, so incoming names are sanitized for the local OS:
characters invalid on Windows (`<>:"/\|?*`, control chars), reserved names (`CON`, `NUL`,
`COM1`…), trailing dots and spaces, over-length paths (use `\\?\` long paths on Windows), and
case-insensitive collisions. The original name is kept in metadata.

---

## 9. GUI design

A classic native desktop layout, nothing web-like. **(changed)** The pages are tabs along the
top rather than a sidebar, and there is no toolbar: *Add Friend* and *My Friend Code* are
buttons on the Friends page (and in the Friends menu).

```
┌ Relvia ───────────────────────────────────────────────────────────────┐
│ File  View  Friends  Help                                             │
│ [Search] [Transfers] [Friends] [Browse] [My Shares]                   │
├───────────────────────────────────────────────────────────────────────┤
│  (active page)                                                        │
│                                                                       │
│                                                                       │
│                                                                       │
├───────────────────────────────────────────────────────────────────────┤
│ ● 3/4 friends online   ↓ 12.4 MB/s   ↑ 1.1 MB/s   Hashing 41%         │
└───────────────────────────────────────────────────────────────────────┘
```

- **Search**: query box with live results (debounced), filter bar, `QTreeView` with
  name / size / type / sources / friends columns. Expanding a result shows each source's filename
  and path. Double-click or context menu → Download / Download to….
- **Transfers**: download and upload tabs. Rows show progress via a custom delegate, speed, ETA and
  source count. Selecting a download shows a detail pane with a **chunk map** (a custom-painted
  strip coloured by source and state) and a per-source table (speed, outstanding requests,
  strikes).
- **Friends**: list with online status, address, last seen, latency, shared size. Actions: Add
  Friend (paste-code dialog with live validation and fingerprint display), Copy My Code, Remove,
  Block, Rename (local nickname), per-friend limits. Pending friend requests appear here.
- **Browse**: friend selector + folder tree + file list (like Explorer). Download file or folder.
  **(added)** *My Shares* at the top of the friend list browses our own list, with a *Show*
  list beside it: *All my shares*, or *What <friend> sees* for each friend (§7). It has no
  download actions; instead a file opens (double-click, *Open*, *Show in Folder*) through the
  path mappings (§9a), as in Transfers. It follows the index as it changes, and is missing
  when the daemon lacks `shares.browse`.
- **My Shares**: shared folders with permissions and status (files, size, hashing progress),
  add/remove, rescan.
- **Settings dialog** (`QTabWidget`): General (start with OS, minimize to tray), Network (port,
  UPnP, addresses, relay opt-in), Transfers (folders, limits, slots), Hashing (threads, per-volume
  limits), Privacy (friend requests), Advanced (log level, data dir).
- **System tray** icon with speeds tooltip, pause-all, open, quit. Desktop notifications for
  "download complete", "friend request" and "friend online" (each configurable).
- **Daemon lifecycle**: the GUI connects to a running daemon or, for the local profile, starts
  one. It shows a clear "not connected" state with retry. Closing the GUI leaves the daemon
  running by default (configurable).
- **GUI-only mode (no local daemon)**: the GUI never needs a daemon on the same machine.
  - The local "This computer" profile is optional. It's only offered if a local daemon binary
    is installed, and can be removed or hidden. The GUI never starts a local daemon unless the
    user chose to use the local profile.
  - First run with no local daemon opens a welcome dialog that offers *Connect to a remote
    daemon* (host, port, pairing code), plus *Set up Relvia on this computer* only if the daemon
    is installed.
  - The GUI opens the last-used profile on startup (or a chosen default), so a NAS-only user goes
    straight to their NAS.
  - Tray, notifications and autostart work the same in GUI-only mode. Notifications come from
    the remote daemon's events. "Start with OS" starts only the GUI.
- **First-run setup wizard** (shown for any daemon that hasn't been set up, local or remote):
  display name → download folder + *"Share files you download with your friends
  (recommended)"* (pre-ticked) → other folders to share → network check (port, UPnP result) →
  your friend code. Headless equivalent: `relvia setup` (interactive) or config-file keys, with
  the same default.
- **Connection profiles**: *File → Connect to* lists profiles: "This computer" (local socket)
  plus any number of paired remote daemons ("NAS", "Server"…). The active profile is shown in the
  title bar and status bar (e.g. `Relvia — NAS`). *Manage Connections* lets you add a remote
  daemon (host, port, pairing code), rename, re-pair, remove, and edit **path mappings** (§9a).
  Each profile remembers its own window layout.
- **Remote-aware folder pickers**: wherever a daemon-side folder is chosen (adding a share,
  download folder), a dialog browses the daemon's filesystem through `fs.listDirectory`. If
  path mappings exist, the user can instead pick a folder with the native dialog, and the GUI
  translates it back to the daemon path (§9a).
- **Settings → Remote control** (shown when connected to a daemon): enable or disable the remote
  listener, listen address and port, show a pairing code, and list or revoke paired controllers.
- Follows system light/dark theme. Uses system icons where available, plus a small consistent
  bundled icon set. Keyboard shortcuts and accessibility names throughout.

### 9a. Path mapping (remote daemons)
When the daemon runs on another machine, its paths (e.g. `/volume1/media/Movies/x.mkv`) mean
nothing to the desktop unless the desktop has the same storage mounted. Path mappings tell the
GUI how to translate. They live **in the GUI** (per connection profile, stored in `QSettings`);
the daemon neither knows nor cares about them.

**Editor** (*Manage Connections → [profile] → Path Mappings*): a table of rules:

| Daemon path | Local path | |
|---|---|---|
| `/volume1/media` | `Z:\media` | ✔ |
| `/volume1/downloads` | `\\nas\downloads` | ✔ |
| `/srv/share` (Linux desktop example) | `/mnt/nas/share` | ✔ |

Each rule has a **Browse…** button per side: the daemon side uses the remote picker, the local
side the native folder dialog. Rules can be added, edited, reordered and toggled.

**Test mapping:** the GUI asks the daemon to list the daemon-side folder, lists the local folder
itself, and compares entry names and sizes. It reports **OK**, **Partial**, **Not found** (e.g.
the share isn't mounted, or the drive letter is wrong) or **Mismatch** (looks like a different
folder). It also runs automatically when a profile connects and again before an Open action
whose last check failed.

**Translation rules:**
- Longest-prefix match on **whole path components** (`/volume1/media2` does *not* match the
  `/volume1/media` rule).
- Separator conversion (`/` ↔ `\`). Case-insensitive matching when the *daemon* runs on Windows
  (`daemon.status` reports its OS). Unicode-normalized comparison (NFC), since macOS and
  Samba sometimes store NFD names.
- **Reverse translation** (local → daemon) for native-dialog folder picking. If the picked local
  folder isn't under any mapping, the GUI says the daemon can't see it and offers the remote
  browser.
- The local profile behaves as an implicit identity mapping, so the same code paths are used
  everywhere.

**What mappings enable:**
- **Open file** and **Show in folder** (Explorer `/select,` on Windows; the
  `org.freedesktop.FileManager1.ShowItems` D-Bus call, falling back to `xdg-open` on the parent
  folder, on Linux) for completed downloads, the user's own shared files, and items in
  *My Shares*.
- "Download complete" notifications become clickable (open file / show in folder).
- Dragging a completed download out of the Transfers list into other applications, as a
  local file URL.
- A **"Browse locally"** action on shared folders that opens the mapped folder in the system file
  manager.
- Native folder dialogs as an alternative to the remote picker, as above.

**When no mapping applies**, those actions stay visible but disabled, with a tooltip ("No path
mapping covers `/volume1/x`") and a *Set up path mapping…* link that opens the editor pre-filled
with a suggested rule (the file's top-level daemon folder). *Copy daemon path* is always
available.

**(later, optional) Fetch to this computer** (§2a) is the fallback when there's no mount at all.

---

## 10. Daemon API (JSON-RPC sketch)

```
daemon.status (incl. version, apiVersion, features, OS, path separator, profile name,
        service: runs as the Windows service, §2b; absent = false)
daemon.shutdown (refused by the Windows service) / daemon.subscribe(topics)
remote.status / remote.configure(enabled, listen) / remote.createPairingCode
controllers.list / controllers.revoke(id) / controllers.rename(id)
pair.prove / auth.login          (the only methods allowed before a remote session logs in)
identity.get / identity.setName / identity.friendCode / identity.export / identity.import
friends.list / friends.parseCode(code) / friends.add(code) / friends.remove(id) / friends.rename(id)
friends.block(id) / friends.unblock(id) / friends.blocked / friends.getSettings / friends.setSettings
friends.requests / friends.acceptRequest / friends.rejectRequest / friends.rejectAll / friends.setLimits
shares.list / shares.add(path, permissions) / shares.remove / shares.setPermissions / shares.rescan
index.status / index.pause / index.resume
browse.list(friendId, path, offset, limit)   (pages of at most 5000 entries)
shares.browse(asFriend?, shareId, path, offset, limit)   (our own list, all or as one friend
        gets it; same listing as browse.list; feature "shares.browse")
search.query(text, filters, limit) → grouped results
downloads.list(offset, limit) / downloads.add(rootHash, size, name, targetDir) / downloads.addFolder(...)
downloads.pause / resume / cancel / setPriority / detail(id)
uploads.list
settings.get / settings.set
net.status / net.check / net.getSettings / net.setSettings(listenPort | listenAddress, addresses, portMapping, lanDiscovery, introductions, stun, stunServers, relay, relayLimit)
fs.roots / fs.listDirectory(path)   (remote folder pickers, path-mapping tests)
log.tail
update.status / update.setSettings(check) / update.checkNow   (Phase 7b)
Events: friend.status, friend.listChanged, friend.requestsChanged, friend.blockedChanged,
        friend.settingsChanged, identity.changed, index.progress, download.progress, download.state,
        upload.progress, settings.changed, net.reachability, net.settingsChanged,
        remote.statusChanged, remote.controllersChanged, update.changed,
        daemon.eventsDropped (to one session, whatever it subscribed to: events on these topics
        didn't fit in its queue, so reload what they describe)
```

`fs.*` methods are available only to the local user or paired controllers, are read-only, and
list names, types and sizes only. They never return file contents.

---

## 11. Security summary

- Every peer connection uses TLS 1.3 with mutual key pinning. No CAs, no plaintext mode.
- Only trusted keys can connect. Friend requests (if enabled) get a restricted pre-trust
  handshake and are rate-limited. The pending list is bounded per network and expires (§4).
- Content is integrity-checked per chunk against a root hash. Bad data can't be written to disk
  and sources that send it are penalised.
- No path-based requests. Uploads resolve only through our own permission-filtered hash index.
- **(added)** The daemon never shares its own files: those directly in its data and config
  folders (identity key, database, config) and its log folder are skipped inside any share,
  and those folders can't be shared themselves. Subfolders stay shareable (the system service
  keeps its downloads in `/var/lib/relvia/downloads`). Key and database file names are also
  in the default ignore list.
- Local IPC is restricted to the current OS user (socket permissions / pipe ACL).
  A Windows service's pipe is restricted to the local group `Relvia Users`, which initially
  holds only the installing user. Clients accept that pipe only from a process with the
  service's SID, and the service runs as a virtual account with no file access beyond what
  it is granted (§2b).
- Introductions and relays never reveal a node's address without that node's consent.
- Protocol and friend-code parsing are fuzzed (Go native fuzzing, `go test -fuzz`); message sizes have hard limits.
- The remote control port is off by default. It needs TLS with a pinned daemon certificate
  and a controller token issued at pairing (the daemon stores only its hash). Pairing codes are
  single use, expire, and are bound to the daemon's certificate. Failed pairing and login
  attempts are rate-limited. Friend keys and controllers are separate trust lists on separate
  ports.
- Controller tokens are stored in the OS keychain (Windows Credential Manager, or the Secret
  Service on Linux). Where no keychain is available they fall back to the GUI's settings (an
  owner-only file on Linux), and tokens found in the settings are moved to the keychain.
  A keychain that is locked, refuses, or isn't running yet is not the same as a missing
  token: the GUI says so and offers *Try Again*, and never logs in with an empty token (the
  daemon would count it as a failed login). After pairing again, the GUI offers to revoke the
  replaced controller.
- The update check (Phase 7b) is off until the user turns it on. It sends only
  `Relvia/<version>` to our own domain over HTTPS, never downloads or runs anything, and
  passes on only links to our own domain. Versions that friends announce
  are shown, never acted on.
- Out of scope: hiding *that* you use Relvia from network observers, and protecting against a
  trusted friend misusing files you shared with them.

---

## 12. Data and configuration locations

| | Windows | Linux |
|---|---|---|
| Config | `%APPDATA%\Relvia\config.toml` | `$XDG_CONFIG_HOME/relvia/config.toml` |
| Identity key, DB | `%APPDATA%\Relvia\` | `$XDG_DATA_HOME/relvia/` |
| Logs, crash reports | `%LOCALAPPDATA%\Relvia\logs\` | `$XDG_STATE_HOME/relvia/logs/` |
| IPC | `\\.\pipe\relvia-<user>` | `$XDG_RUNTIME_DIR/relvia/daemon.sock` |
| Autostart | Startup registry key / optional Windows service | systemd `--user` unit, or a system unit for servers/NAS |
| GUI profiles & path mappings | `QSettings` (registry, `HKCU\Software\Relvia`) | `QSettings` (`~/.config/Relvia/relvia-gui.conf`) |

A Windows service (§2b) keeps its config, data and logs in `%ProgramData%\Relvia`
and listens on `\\.\pipe\relvia`.

**Headless/NAS:** all daemon locations can be overridden with `--home` or `RELVIA_HOME`. The
Docker image uses `/config` (identity, DB, config, logs) and `/downloads`, and expects shared
folders mounted as volumes. It exposes UDP 47530 (peers) and TCP 47531 (remote control).
Controller tokens of the GUI are in the OS keychain (Windows Credential Manager, the Secret
Service), not in `QSettings`.

---

## 13. Phased implementation

Each phase ends with something runnable and tested.

### Phase 0 — Foundations
- `LICENSE` (GPL-3.0), copyright `DrakiaXYZ`, SPDX headers on all source files.
- Go module, CMake/Qt project, CI on Windows + Linux (build, `go vet`, `staticcheck`,
  `gofmt`, `go test -race`). Cross-compile check for linux/arm64 and linux/armv7.
- Daemon: config loading, data dirs, logging, single-instance lock, JSON-RPC server with a
  transport abstraction (local socket implemented now, TCP+TLS slot ready), `daemon.status`.
- GUI: main window shell, `DaemonClient` over a transport abstraction, connection-state
  handling, status bar.
- `relvia` CLI with `status`.
- **Exit**: GUI launches on both OSes, starts or connects to the local daemon, shows status.
- **Status: done (2026-12-17).** Notes for Phase 0b:
  - The GUI's `JsonRpcConnection` is built directly on `QLocalSocket`. Phase 0b generalises it
    to any `QIODevice`-style transport (adding `QSslSocket`). The daemon's server already
    accepts any `net.Listener`.
  - The Linux build and tests run headless in CI (Debian 13 / Qt 6.8.2). The Linux GUI hasn't
    been checked visually on a real desktop yet.
  - On Windows, Qt test output needs `QT_FORCE_STDERR_LOGGING=1` (set by CMake) to show up
    outside a console window.

### Phase 0b — Remote control
- Daemon controller identity and TLS listener, pairing (codes, session-bound HMAC proofs, rate
  limiting), authorized-controllers store, revocation, `relvia pair` / `relvia controllers`.
- `fs.roots` / `fs.listDirectory`.
- GUI: connection profiles, *Connect to remote daemon* + pairing dialog, *Manage Connections*,
  remote folder picker, Settings → Remote control.
- GUI-only mode: optional local profile, first-run welcome dialog, default profile on startup.
- **Exit**: a desktop GUI pairs with a daemon on another machine (Linux VM or NAS), controls it
  exactly like a local one, and loses access as soon as it's revoked. A GUI installed on a
  machine with **no daemon installed** works fully against the remote daemon.
- **Status: done (2026-12-17).** Pairing, login, pinning and revocation are covered by daemon
  tests and by a GUI end-to-end test against a real daemon. The exit test used a Linux daemon in
  a Docker container (enabled and paired with the `relvia` CLI there), reached through the
  Windows host's LAN address by a GUI with no daemon installed. It checked pairing, control
  (`daemon.status`, `fs.*`, controllers), automatic reconnection after a daemon restart, loss of
  access on revocation (no retry loop) and Pair Again, a wrong code being refused, and a
  reinstalled daemon being reported as an identity change. Not yet tried: a separate physical
  machine on the LAN (Windows firewall prompts and the like). Notes:
  - Pairing uses a certificate-bound HMAC and controller tokens instead of controller keypairs
    and TLS exporters (see §2a for why).
  - The remote folder picker moves to Phase 2, where shares are first added; `fs.roots` and
    `fs.listDirectory` already exist. Per-profile window layout moves to Phase 7.
  - Startup opens the last-used profile. There's no separate "default profile" in the UI yet.
  - The daemon's `--remote-listen` option (or `RELVIA_REMOTE_LISTEN`) overrides the stored
    setting, and the GUI then shows the listener as managed by the command line.

### Phase 1 — Identity and friends
- Key generation and storage, fingerprints, friend code encode/decode/sign (with fuzz target).
- QUIC endpoint, pinned-key verifier, hello handshake, control stream, ping/latency.
- Trust store; add, remove, block; reconnect loop with backoff; duplicate-connection resolution.
- Friend requests (pending trust).
- GUI: Friends page, Add Friend dialog, copy my code.
- **Exit**: two daemons on different machines (or loopback ports) befriend each other, connect,
  show online, and drop immediately when one removes the other.
- **Status: done (2026-12-17).** Covered by peer tests (mutual add, request flow, requests off,
  remove, block, simultaneous dials, restart), a daemon test that drives two daemons through the
  control API, and a GUI end-to-end test through `FriendsService` and `FriendsModel`. The exit
  test also ran across OSes: a Windows daemon and a Linux daemon in Docker befriended each other
  through Docker's NAT, showed online with latency, dropped within ~0.1 s of a removal, came
  back as a request (then blocked), and reconnected after a container restart. Not yet tried:
  two physical machines on a LAN (the Windows firewall prompt for UDP 47530). Notes:
  - Control-stream frames are a 4-byte length plus a protobuf `Envelope` (`daemon/proto`,
    generated with buf through `go generate`, so protoc isn't needed). The friend-code signature
    covers the body bytes as sent, so re-encoding never matters.
  - Removing a friend who still has you makes their next attempt a friend request, as §4
    intends; Block stops that. A requester retries every minute, which is what reconnects them
    when the accepting side can't dial back through NAT.
  - The peer port is `[peer] listen` in `config.toml` (default `:47530`), overridable with
    `--peer-listen` / `RELVIA_PEER_LISTEN`; extra friend-code addresses go in `[peer] addresses`.
    Editing these in the GUI comes with Settings → Network (Phase 6).
  - The display name defaults to the OS user name until set (`relvia name`, or My Friend Code →
    Change). The identity key, the remote-control key and identity backups are owner-only:
    mode 0600, and on Windows a protected DACL for the current user and SYSTEM.
  - Friends are addressed by full ID, fingerprint (`RLV-…`) or an unambiguous prefix in the API
    and CLI.

### Phase 2 — Indexing
- Share config and permissions, scanner, worker-pool hashing with per-volume limits, SQLite cache,
  watcher + periodic rescan, pause/resume, progress events.
- GUI: My Shares page, hashing progress in the status bar.
- GUI: **path mapping** editor, translation engine (unit-tested: component boundaries,
  separators, case rules, NFC), *Test mapping*, native-dialog folder picking via reverse
  mapping, *Browse locally* on shares.
- **Exit**: indexes a large test tree (e.g. 100k files / 500 GB); restart rescans in seconds;
  edits are picked up live. With a remote daemon, shares can be added by picking a mapped
  folder on the desktop.
- **Status: done (2026-12-17).** Daemon: store schema, `internal/index` (scanner, hasher,
  watcher), `shares.*`/`index.*` API, `relvia shares` / `relvia index`. GUI: `SharesService`,
  My Shares page (pause/resume, rescan, edit visibility, *Browse Locally*, *Set Up Path
  Mapping…*), Share dialog (remote picker or mapped local folder), `RemoteFolderDialog`,
  status-bar indexing indicator, `PathMapper` engine (`tst_pathmapping`), path mappings per
  profile with an editor and *Test mapping* (File → Path Mappings…, Manage Connections).
  Tests pass on Windows and Linux (Debian 13 / Qt 6.8, daemon with `-race`). Exit test on
  Windows (NVMe): 100,016 files / 19.1 GiB indexed in 31 s (~620 MiB/s average, ~870 MiB/s on
  large files); a restart rescans in ~1.1 s including daemon startup; live adds and deletes
  show up in ~3.2 s (2 s debounce). Not tried: a real 500 GB tree (extrapolates to ~10 min at
  that speed), and adding a share by picking a mapped folder against a real remote daemon with
  a mounted share (covered by the engine's unit tests and a local *Test mapping* run).
  Notes:
  - API is `shares.update` (name, visibility, friends, threads) rather than
    `shares.setPermissions`. Events: `index.progress` (every 500 ms while busy, once when idle)
    and `share.listChanged` (config changes, and whenever the index revision moves).
  - Nested or overlapping shares are refused. A missing share root (unmounted drive) keeps its
    index and reports an error on the share instead of deleting entries; unreadable subfolders
    likewise keep their entries.
  - Per-volume limit defaults to 2 files at a time (sequential reads, chunks hashed in parallel
    across cores); SSD/HDD detection isn't done, `threads` per share overrides. Hashing threads
    run at background priority (Windows thread background mode; Linux idle ioprio + nice 10).
  - On Windows the file ID isn't recorded (size + mtime only); on Unix it's `dev:inode`.
  - Scans work one folder at a time (`files.dir` column, migration 4): each folder's entries
    are compared with that folder's rows, changed files stream into the hashing pipeline, and
    folders the walk didn't reach are dropped afterwards. Memory no longer grows with share
    size (only the set of folder names visited is kept).
  - Watching: on Windows one recursive `ReadDirectoryChangesW` handle per share root (no
    per-folder handles, so folders can still be renamed; reopened every minute after errors,
    then a full rescan). On Linux, inotify watches per folder as scans walk them, within a
    budget (`[index] max_watches`, default half of `fs.inotify.max_user_watches`). A share
    that doesn't fit, or hits the kernel limit, is dropped from watching entirely rather than
    watched partially. Subfolder scans skip anything under ignored, hidden or symlinked
    folders, since a recursive watcher reports changes there too.
  - Each share has a "watch for changes" setting and its own full-rescan interval (0 = the
    daemon's `[index] rescan_interval`, default 6h). `shares.list` reports `watch`:
    `watching`, `off`, `tooManyFolders` or `unavailable`; CLI `--watch on|off`, `--rescan`.
  - Later (Phase 7): cheaper safety rescans, e.g. only opening folders whose mtime changed.
  - Removed friends stay in shares' friend lists for now; Phase 3's per-friend list filtering
    must only consider current friends.
  - Path mappings are stored as JSON in the profile's `pathMappings` setting. *Test mapping*
    runs on demand only; running it automatically on connect and before Open actions comes
    with those actions in Phase 4. *Copy daemon path* also comes with Phase 4's file actions.

### Phase 3 — File lists, browse, search
- File-list snapshot and delta sync with revisions, filtered by permission.
- Normalizer, tokenizer, vellum-backed fuzzy index, ranking, grouping by hash, filters.
- GUI: Browse page, Search page.
- **Exit**: search across several friends returns grouped, ranked results in < 50 ms on 500k
  entries; the "The Avengers" test cases and others pass in a ranking test suite.
- **Status: done (2026-12-18).** Daemon: peer file-list messages and extra QUIC streams
  (`filelist/1` Hello feature), store tables for friends' lists (migration 6),
  `internal/search` (normalizer, tokenizer, in-memory index with a vellum FST for prefix and
  typo matching, ranking, grouping), `internal/filelist` (serving, fetching, browse, search),
  API `browse.list` / `search.query` / `filelist.changed` event, friends' `sharedFiles`,
  `sharedBytes`, `listState`, `listError`, `listSyncedAt`, CLI `relvia browse` / `relvia
  search` and a SHARED column in `relvia friends`. GUI: `FileListService`, `SearchModel`,
  Search page (live, debounced; type, size, friend and online-only filters; identical files
  grouped with their copies underneath; refreshes when lists change, keeping the selection),
  Browse page (folder tree loaded lazily, folder contents, breadcrumb, works offline from
  the last list received, opens at a search result's folder), Shared column and *Browse
  Files* on the Friends page, Ctrl+F for Search (`tst_filelists`). Exit test
  (`RELVIA_SEARCH_SPEED=1 go test ./internal/search -run Speed`): 500k synthetic entries
  across 5 friends index in 1.8 s, and every benchmark query takes 1–18 ms except the
  one-letter "s" (166k hits grouped into 131k results) at 43 ms. `TestRanking` covers
  "The Avengers", years, episode codes, typos, prefixes, joined words, apostrophes,
  folder-only matches and diacritics. Tests pass on Windows and Linux (Debian 13 / Qt 6.8,
  daemon with `-race`).
  Notes:
  - Sync: the requester sends its view token (a hash of the visible share list) and last
    revision; a changed view, a revision below the tombstone floor or a fresh friend gets a
    full snapshot, otherwise a delta. Replies stream zstd-compressed frames per folder; the
    receiver applies them in batches of 5000 and records the revision at the end, so an
    interrupted snapshot is fetched in full again. Changes are announced on the control
    stream, at most every 2 s. Tombstones are pruned to the newest 200,000 at startup and
    daily.
  - **(added)** A full snapshot doesn't empty the copy it replaces. It is staged beside it:
    in SQLite as a new generation of the friend's `remote_files` rows, in memory as a
    second tree under a spare search-index owner that searches skip. When the end frame
    checks out, the generation in `remote_lists` and the tree swap in one step, and the old
    generation's rows are deleted in batches afterwards (or at the next start). Until then,
    and if the transfer fails, Browse, Search and the download sources use the old copy.
  - Only current friends see shares or keep stored lists: a removed friend's list is
    deleted, also at startup. `shares.update` still accepts any valid ID in a share's friend
    list.
  - The search index holds friends' files only (not our own), is built from SQLite at
    startup and kept in memory. Folders are not search results; a folder name match counts
    at half weight.
  - Ranking puts fewer unmatched words first, so for a one-word query short names can
    outrank films (e.g. `avengers poster.jpg` above `The Avengers (2012).mkv`). There is no
    preference by file type; worth revisiting with real lists.
  - Downloading from Browse and Search, and double-click actions on files, come with
    Phase 4. Ctrl+F jumps to the Search field instead of a separate toolbar search box.
  - Files we already have are marked: `browse.list` files and `search.query` results carry
    `have` (our copy with the same hash and size, from any of our shares, including ones
    visible to nobody), and the GUI draws them in a green tint of the text colour with a
    tooltip naming our copy. Files outside our shares, or not yet hashed, aren't detected;
    Phase 4 adds in-progress downloads (§8 keeps the download folder indexed either way).

### Phase 4 — Single-source transfers
- Hash-list exchange and verification, chunk request streams, upload server, part files,
  persisted bitfields, resume, completion/move, filename sanitization, queue and pause/cancel.
- GUI: Transfers page (basic), with Open file / Show in folder / drag-out through path mappings
  and disabled states with a *Set up path mapping…* hint when none applies.
- **Exit**: large downloads complete, survive daemon restarts and network drops, and are
  byte-identical. A download made by a NAS daemon opens on the desktop through a mapping.
- **Status: done (2026-12-18).** Daemon: peer messages `HashListRequest`/`Reply` and
  `ChunkRequest`/`Reply` on their own QUIC streams (`transfer/1` Hello feature),
  `internal/transfer` (upload server, single-source download manager, part files, bitfields,
  queue, filename sanitising), store tables `downloads` and `download_groups` (migration 7),
  API `downloads.list` / `add` / `addFolder` / `pause` / `resume` / `cancel` / `clear` /
  `move` / `getSettings` / `setSettings`, `uploads.list`, events `download.state`,
  `download.listChanged`, `download.progress`, `download.settingsChanged`,
  `upload.progress`, `downloading` on `browse.list` files and `search.query` results, config
  `[transfers] download_dir` / `share_downloads`, CLI `relvia get` / `relvia downloads` /
  `relvia uploads`. GUI: `TransfersService`, `DownloadsModel` / `UploadsModel`, Transfers page
  (downloads in queue order with folder downloads as expandable rows, uploads, pause, resume,
  move, cancel with an option to keep the partial data, clear finished), Open / Show in Folder
  / drag-out / Copy Daemon Path through path mappings with the *Set Up Path Mapping…* hint,
  automatic *Test mapping* (`MappingHealth`), Download / Download To… / double-click in Browse
  and Search (files and folders), files being downloaded tinted blue, Settings ▸ Downloads,
  transfer speeds in the status bar (`tst_transfers`). Exit test: a NAS daemon in Docker
  downloaded 3 GiB, 1.5 GiB and 2 GiB files from a Windows daemon. Along the way the NAS
  daemon was restarted (`docker restart`), its network was cut for 20 s (`docker network
  disconnect`) and the source daemon was killed and restarted. All three files ended
  byte-identical (SHA-256). The GUI on the desktop, paired with the NAS daemon, then showed
  the downloads. Open was disabled with the hint until a `/downloads` mapping was added. A
  wrong mapping was reported as *Not found*, and the right one checked *OK* and resolved to
  the file on this computer. Tests pass on Windows and Linux (Debian 13 / Qt 6.8, daemon with
  `-race`).
  Notes:
  - Part files are named by content (`<root hex>.part` in `.relvia-incomplete`), so adding a
    cancelled-but-kept or re-added file resumes it. Downloads into the download folder keep
    their part files in its incomplete folder. Downloads to other folders use one inside the
    chosen folder, and those folders are not indexed.
  - Progress (an fsync, then the bitfield) is saved every 5 s and when a download stops. Each
    chunk is verified on arrival and again by the uploader against its index before sending.
    A source that sends bad data three times is avoided for that file.
  - Errors on our side (disk full, no permission) pause the download with the message.
    Missing or unavailable sources keep it queued with a backoff. "waiting" means no online
    friend has the file. Free space (+64 MiB) is checked before a download starts.
  - The download folder (default `~/Downloads/Relvia`) becomes a share the first time it is
    used, visible to all friends or nobody (`shareDownloads`, default on). A folder inside
    another share uses that share's visibility. The setup wizard asks (pre-ticked), and it's
    also in Settings ▸ Downloads. Completed downloads go straight into the index.
  - Uploads: 32 slots (BUSY beyond), an LRU of 16 open handles closed after 30 s idle and
    opened with `FILE_SHARE_DELETE` on Windows, so users can still delete or rename shared
    files. A file whose size or mtime changed is not served, and its share is rescanned. The
    uploads list is kept in memory only. Per-friend fairness and rate limits are Phase 5.
  - `downloads.move` (top, up, down, bottom) stands in for `setPriority`. There is no
    `downloads.detail` yet; per-source detail comes with swarming.
  - SQLite transactions now begin `IMMEDIATE`. Deferred ones failed with
    `SQLITE_BUSY_SNAPSHOT` under concurrent downloads.
  - The Go race detector crashed randomly on Windows ("timer data corruption", faults in
    unrelated code) in the transfer tests, so CI ran `-race` on Linux only for a while.
    **Resolved** by Go 1.26.12 (see Phase 6c): CI runs `-race` on Windows too.
  - A download whose source vanishes stays *active* until QUIC's idle timeout (~25 s) notices.
    It then reconnects or waits for the friend.

### Phase 5 — Multi-source swarming
- Source discovery, `HaveMap` and `HaveUpdate`, partial sources, adaptive per-source pipelines,
  rarest-first, slow-source re-request, endgame, strikes.
- Upload slots and fairness, global and per-friend rate limits.
- GUI: chunk map, per-source detail.
- **Exit**: on a simulated network (rate-limited loopback peers), download speed with N sources
  approaches the sum of their caps; a corrupting peer is detected and dropped without corrupting
  the output.
- **Status: done (2026-12-18).** Protocol: `HaveQuery` / `HaveMap` / `HaveUpdate` /
  `HaveCancel` (types 32–35), `TRANSFER_MISSING_CHUNK`, and the `swarm/1` Hello feature.
  Daemon: a swarm coordinator per download (`internal/transfer/swarm.go`) with per-source
  adaptive pipelines (rate × RTT, 2–32 requests, at most 96 per download), rarest-first with a
  lowest-first fast path when every source is complete, slow-source re-requests, an endgame
  that duplicates only when it should finish sooner, and three strikes for damaged chunks.
  Also: availability subscriptions and partial sources (`availability.go`), fair upload slots
  (round-robin, an equal share per active friend, default 16), overall and per-friend
  upload/download limits (`limits.go`, token buckets), store migration 8 (friend limits), API
  `downloads.detail` (chunk map plus per-source state), `friends.setLimits`, settings
  `uploadLimit` / `downloadLimit` / `uploadSlots`, `sources` / `current` on downloads and
  progress events, `partial` on uploads. CLI: `relvia downloads show ID` (text chunk map and
  sources), `downloads settings --up/--down/--slots`, `friends limit ID --up --down`. GUI: a
  detail pane under the downloads list with a chunk map coloured per friend and a sources
  table (state, has, speed, requests, received, damaged), "Alice + 1 more" in the From
  column, Settings ▸ Transfers ▸ Speed, and *Speed Limits…* on the Friends page.
  Exit test: `TestSwarmSpeed` runs rate-limited loopback peers and requires 75% of the summed
  caps. It typically reaches 85–91% with 6 sources at 4 MiB/s and 97% with 4 at 8 MiB/s
  (`RELVIA_SWARM_SOURCES` / `RELVIA_SWARM_CAP` change the setup); the shortfall is
  start-up time in a 3 s test. `TestDamagedSource` has a peer corrupt its chunks. It is
  dropped after three strikes and the file ends byte-identical. `TestSwarmEndToEnd` does the
  same through three real daemons. In the GUI, two friends capped at 9 and 5 MiB/s delivered
  14.0 MiB/s. Tests pass on Windows and Linux (Debian 13 / Qt 6.8, daemon with `-race`).
  Notes:
  - Unfinished downloads are offered to friends as partial sources, but only to friends who can
    see the share the download is going into. A partial source answers MISSING_CHUNK for
    chunks it doesn't have yet. Uploads from partials show as "(you're downloading it too)".
  - Peers learn availability by asking (`HaveQuery`) when a download starts. While they're
    subscribed, they get `HaveUpdate`s batched every 500 ms. Subscriptions end with
    `HaveCancel`, the download, or the session.
  - A source with no measurements yet counts as slow after 2 s, so a source that never
    delivers doesn't hold chunks hostage.
  - Limits are charged in 16 KiB pieces with a burst of max(64 KiB, limit/20). Per-friend
    limits apply on top of the overall ones. Friends' limits persist in the store; overall
    limits and slots are download settings. Scheduled limits (time-of-day) wait for Phase 7.
  - `downloads.detail(id, cells)` sums the map into at most 4096 cells, each reporting
    missing, requested, partly, done, or done from a given peer. The GUI asks for one cell
    per two pixels and polls once a second while the pane is visible.
  - Upload slots replace Phase 4's fixed 32. A friend may queue 64 requests and wait up to
    15 s for a slot before getting BUSY.

### Phase 6 — Reachability
- UPnP/NAT-PMP/PCP mapping, observed-address gossip, address updates, LAN discovery,
  DDNS hostnames in codes, introductions and hole punching via a mutual friend.
- **Reachability diagnostics**. These are what decide whether the relay stretch goal is needed,
  so they must give specific answers, not just "it doesn't work":
  - **Port status**: open / mapped via UPnP / NAT-PMP / unreachable. Checked by asking a
    connected friend to dial back to our advertised address.
  - **CGNAT detection**: the router's UPnP/NAT-PMP-reported external IP is in `100.64.0.0/10`
    or another private range, or differs from the address friends observe us at.
  - **Symmetric NAT detection**: different friends observe us at different external *ports*
    for the same local socket.
  - A resulting **reachability class** per node (*Public*, *Mapped*, *NAT (punchable)*,
    *Symmetric NAT*, *CGNAT*, *Unknown*), shown in Settings → Network with a plain-language
    explanation and suggested fixes.
  - The class is shared with friends over the control stream, so the Friends page can show
    each friend's class. The list also shows **why** a friend can't be reached (e.g. "both
    of you are behind CGNAT; a direct connection isn't possible"). Pairs that fail every
    method are counted locally; no telemetry leaves the group.
- **Exit**: two friends behind typical home NATs with no manual port forwarding connect
  directly when a mutual friend is online, or when UPnP is available.
- *Stretch*: relay through a mutual friend for symmetric NAT or CGNAT (now Phase 6c).
- **Status: done (2026-12-18), without the relay stretch goal.** Protocol: `Reachability`,
  `DialBackRequest` / `DialBackResult` / `DialBackProbe` and `IntroRequest` / `IntroOffer` /
  `IntroAnswer` / `IntroReply` (types 48–55), the `ReachClass` and `PortStatus` enums, and the
  Hello features `reach/1` and `intro/1`. Daemon: `internal/portmap` (UPnP-IGD v1/v2 via
  goupnp, PCP with NAT-PMP fallback, the gateway from `GetBestRoute` on Windows and
  `/proc/net/route` on Linux). In `internal/peer`: `reach.go` (classification, explanations,
  why a friend is unreachable), `reachmgr.go` (port mapping, dial-back port tests, sharing
  classes), `intro.go` (introductions and hole punching), `lan.go` (LAN discovery), and
  `netwatch.go` (network changes and wake from sleep). `Manager.Rebind` moves the port at
  runtime. Store migration 9 adds each friend's class, port state and failed attempts. Config
  `[peer]` gains `port_mapping`, `lan_discovery` and `introductions`. API: `net.status`,
  `net.getSettings`, `net.setSettings`, `net.check`, events `net.reachability` and
  `net.settingsChanged`, and new fields on friends (`reach`, `reachPort`, `via`,
  `introducedBy`, `unreachable`, `failedAttempts`). CLI: `relvia net [status|check|set]` and a
  REACH column in `relvia friends`, with notes on why a friend is unreachable. GUI: Settings ▸
  Network (diagnosis, port test with *Test Again*, mapping, what friends see, the friend code's
  addresses, port, extra addresses and the three switches). The Friends page gains a
  Reachability column, a warning icon on friends no method reached, and the reason in the
  tooltip.
  Exit test: `scripts/nat/nat-test.sh` builds two home networks behind Linux NAT routers in
  Docker. The routers have no port forwarding and drop unsolicited inbound traffic, and a
  third friend is public. With 15 ms of latency per router (`NETEM`), the two NATed friends
  connect directly through the public friend's introduction within 2 s. With `UPNP=1`
  (miniupnpd on one router, introductions off), they connect through the UPnP mapping within
  1 s, and `NOUPNP=1` does the same with PCP. The port test, class sharing, CGNAT and
  symmetric-NAT detection, LAN discovery, introductions (accepted and refused) and rebinding
  have peer tests on loopback. Tests pass on Windows and Linux (Debian 13 / Qt 6.8, daemon
  with `-race`).
  Notes:
  - Port tests: a friend dials us back from a fresh UDP socket, so the result isn't
    affected by the NAT mapping our own connection already opened. It sends `DialBackProbe`
    instead of Hello, with our key pinned. It dials only addresses at the IP our connection
    comes from, at most 4 of them, and at most one request per 10 s.
  - Symmetric NAT is decided when two friends outside our network see different ports.
    CGNAT is decided when the router's own external address is in `100.64.0.0/10`. The
    router's external address being private (double NAT), or differing from what friends
    see, is reported too.
  - Hole punching against Linux NATs only works when both sides' first packets cross in
    flight. A packet that reaches a NAT before its own side's has left is dropped, and the
    NAT then moves that side's mapping to another port. So B tells C to wait half of each
    round trip (`start_after_ms` in `IntroOffer`), which is about when A receives the answer
    and starts dialing. Before that change, a slow helper made every attempt fail. With zero
    latency (Docker without `NETEM`), punching can't work at all.
  - B answers A's request the same way whether C refused, is unknown, or is offline, so A
    can't use introductions to probe who B knows. A tries an introduction at most once per
    friend every 30 s, after a failed dial.
  - LAN discovery multicasts to 239.255.47.53:47532 every 30 s, and when the network changes.
    The beacon carries the port, a nonce and a BLAKE3 tag over our public key, so only
    friends recognise it. LAN discovery and port mapping are off while the daemon listens on
    loopback, which tests do.
  - Address updates reuse `ProfileUpdate`. When the advertised addresses change (a new
    mapping, a new public address or a new LAN address), connected friends get the new list.
  - A network change (new interface addresses, or a jump in wall-clock time after sleep)
    wakes every friend's dial loop, refreshes the mapping, re-sends the LAN beacon and
    discards the old port test.
  - Friend requests to a NATed friend: if B accepts A's request but can't reach A, A only
    notices on its next retry (`requestRetry`, 1 min).

### Phase 6b — STUN
Today our external address comes only from the router (UPnP/PCP) or from friends who are
online. That leaves two gaps:
- A user who forwarded a port by hand, on a router without UPnP, has only a LAN address in
  their friend code until some friend has connected and reported what it sees. So a new
  friend often can't make the first connection unless the user types an extra address into
  Settings.
- The diagnosis stays "unknown" until friends outside the network are online. Telling a
  symmetric NAT apart needs two of them.

Public STUN servers fill both gaps. STUN is used rather than an HTTP "what's my IP" service
because it reports the external **IP and port** of the socket the query comes from. Querying
from the peer socket itself therefore gives the mapping friends would see.

- **Client**: a small STUN Binding client, hand-written or `pion/stun`. It runs on the peer UDP
  socket and shares it with QUIC through `quic.Transport.WriteTo` and `ReadNonQUICPacket`, so
  the answer describes the real mapping.
- **When it runs**: at startup, after a network change or `Rebind`, and every 10–15 minutes.
  Requests time out after a few seconds with one retry. Failures are logged and shown, never
  fatal.
- **Servers**: two by default, on different providers (e.g. `stun.l.google.com:19302` and
  `stun.cloudflare.com:3478`). The list is configurable.
- **One more source of facts**: STUN sits alongside the UPnP/PCP external address and what
  friends observe:
  - Two servers seeing different external ports means a symmetric NAT, known on first run.
  - An external address that differs from the router's reported one points to CGNAT or
    double NAT, as friends' observations already do.
  - If the external address is one of our own interface addresses, there is no NAT (public).
- **Friend code**: when the mapping is endpoint-independent (the same external IP:port from
  both servers), the STUN address goes into the advertised addresses. Changes reach friends
  through `ProfileUpdate` as usual.
- **Port test unchanged**: STUN can't tell whether unsolicited inbound traffic gets through
  (RFC 5780 filtering tests need rare special servers). Friends' dial-back stays the only
  source for open or closed, and the class shared with friends still depends on it. Without a
  port test, STUN alone can give *NAT*, *Symmetric NAT*, *CGNAT* or "probably public, port
  untested".
- **On by default, can be switched off**: config `[peer] stun = true|false` and
  `stun_servers = [...]`, settings keys `net.stun` / `net.stunServers`, the same precedence as
  the other network settings, and fields in `net.getSettings` / `net.setSettings`. Settings ▸
  Network gets a checkbox ("Ask public STUN servers for my internet address") with a note that
  the servers learn our IP address. `relvia net set --stun on|off` does the same from the CLI.
- **Privacy**: the STUN server learns our IP address and when the daemon runs, but not that
  it's Relvia; STUN is everywhere because of WebRTC. Hiding Relvia use from network observers
  is already out of scope (§11). No other data is sent.
- **Display**: `net.status` gains a `stun` object (state, servers asked, the addresses they
  saw, last checked, error). The diagnosis says where each fact came from ("seen by STUN" or
  "seen by Alice"), in the GUI and in `relvia net status`.
- **Tests**: a fake STUN server in tests (including one that reports a different port, to
  simulate symmetric NAT), QUIC and STUN sharing a socket, classification with STUN inputs,
  and settings persistence. Docker: `scripts/nat/nat-test.sh` gains a STUN server on the
  "internet" network, so that a NATed node knows its class before any friend connects, and
  with `MASQUERADE --random` detects a symmetric NAT.
- **Exit**: on first run, with no friends online, a node behind NAT shows its class, and a node
  with a hand-forwarded port has its public address in its friend code. Switching STUN off
  stops all STUN traffic and keeps it stopped after a restart.
- **Status: done (2026-12-18).** `internal/stun` is a hand-written Binding codec (no
  attributes are sent; checked against the RFC 5769 sample) with a test server, and
  `tools/stunserver` runs one for the Docker test and screenshots. `internal/peer/stun.go`
  asks every server at once, through `quic.Transport.WriteTo`, and reads the answers through
  `ReadNonQUICPacket`. It asks at startup, after a network change or `Rebind`, and every 12 min
  (3 min after a round nobody answered). Each request is sent again after 1.5 s and given up
  after 4 s. Each answer counts as soon as it arrives, and a server's last answer stands until
  it answers again. STUN answers are observations next to friends' (`Observation.Server`), so
  the existing rules apply to them: our own address means public, a different router address
  means CGNAT, and the address is advertised unless the NAT is symmetric. Config `[peer] stun`
  and `stun_servers`, settings `net.stun` / `net.stunServers` (an empty list restores the
  defaults, at most 8), `net.status.stun` (state `off` / `pending` / `ok` / `failed` /
  `unavailable`, each server's answer), and `source` / `server` on observations. CLI:
  `relvia net set --stun on|off --stun-server H:P… --default-stun-servers`, and a STUN line
  and "Seen at … by …" in `relvia net status`. GUI: the checkbox with a note naming the
  servers, a STUN row, and "Seen at" naming a friend or a STUN server. The explanation ends
  with who saw us where.
  Exit test: `scripts/nat/nat-test.sh` starts a STUN server at 5.5.5.20 (ports 3478 and 3479)
  and checks A's class before any friend is added: *NAT*, *symmetric* with `--random`, and
  *mapped* with `UPNP=1` (`STUNONLY=1` stops there). With `FORWARD=1` (UDP 47530 forwarded
  by hand on A's router, introductions off), A's friend code carries 5.5.5.11:47530 from
  STUN, and C connects to it directly. The introduction and UPnP runs still pass. Peer tests
  cover switching STUN off (no request reaches the server afterwards, not even after a network
  change or rebind) and persistence across a restart.
  Notes:
  - Ports are compared only among observations made together: the answers of one STUN round,
    and live friends. In the Docker test, comparing STUN's port with friends' marked both
    NATed friends as symmetric. A dialed C's STUN address, the packet was dropped at C's
    router but left an UNREPLIED conntrack entry, and Linux then moved C's own mapping to
    another port. A NAT whose idle mappings expire between rounds would do the same.
  - From a loopback socket (tests, the GUI tests' daemons) only loopback servers are asked,
    and other host names aren't even looked up. From a dual-stack socket IPv4 is preferred,
    since that's where the NAT is.
  - Windows reports ICMP port-unreachable from a dead server as a read error on the shared
    socket. quic-go treats it as temporary and keeps reading; a peer test covers it.

### Phase 6c — Relay through a mutual friend
Promoted from the Phase 6 stretch goal: in real use, friends behind symmetric NAT or CGNAT
(and some home routers that refuse hole punching) can't connect at all, even with
introductions. When every direct method fails, a friend both sides are connected to (B)
forwards their traffic.

**Design: QUIC inside a relayed stream.** A opens a stream to B, B opens one to C, and B
splices the two. A and C then run an ordinary QUIC connection over that path. Each side
wraps its relay stream in a virtual `net.PacketConn` (each packet framed with a 2-byte
length) and gives it to its own `quic.Transport`. A dials and C listens, with the same
TLS 1.3 key pinning as a direct connection (C accepts only A's key and A only C's). So:
- B forwards opaque bytes. It learns that A and C talk, when, and how much, but nothing of
  what. B can't impersonate either side, because it holds neither key.
- The result is a normal `*quic.Conn`, so the session, file lists, transfers and swarming
  work unchanged over a relay. Inner QUIC treats the relay path as one more network path:
  its congestion control adapts to B's speed cap, and A's virtual socket drops packets
  rather than queueing without bound (like a full UDP buffer), so the inner connection
  sees loss rather than an ever-growing delay.
- Relaying UDP datagrams (QUIC DATAGRAM frames) was considered and rejected: QUIC Initial
  packets need 1200 bytes, which doesn't reliably fit in a datagram on the outer path.

**Protocol** (types 56–58, feature `relay/1`, which also means "I accept relayed
connections"):
- `RelayRequest {target}`: the first frame of a new stream from A to B.
- `RelayOffer {from}`: the first frame of a new stream from B to C.
- `RelayAnswer {ok}`: C's answer to B, and B's answer to A, on those streams. After `ok`,
  both streams carry only framed packets.
- `Reachability` gains `relays`: whether the sender relays for friends now, so A asks
  only friends that do and the GUI can say why nobody relayed.
- B answers A the same way whether C refused, isn't B's friend, or is offline (as for
  introductions).

**Rules**
- B relays only between two of its own friends, each over a direct connection (no chains
  of relays), and only while relaying is on. Limits: 32 circuits at once, 8 per requesting
  friend, a shared speed cap over all circuits (both directions; default 1 MiB/s, 0 = no
  cap), a circuit idle for 2 min is closed, and C must answer within 8 s.
- C accepts an offer only from a friend it isn't connected to, naming a friend of C's. Inner
  connections that present any other key are refused by TLS. Offers are rate-limited like
  introductions.
- A tries relays only after a direct dial and an introduction have failed, at most once per
  friend every 30 s. It asks helpers that announced `relays`, lowest latency first, one at a
  time, until one works.
- **Upgrade**: a relayed session is a fallback. Both sides keep trying direct connections
  and introductions every 5 min, and at once after a network change. A direct connection
  always wins over a relayed one (`preferNew`), whoever dialed it. Both sides apply the same
  rule, so they keep the same connection.
- Relayed sessions are kept out of reachability: they give no observed address, never help
  with port tests, introductions or other relays, and don't change the friend's saved last
  address.

**Settings**: "Relay for friends" is opt-in (it costs the relaying friend bandwidth):
config `[peer] relay = false` and `relay_limit` (bytes per second), settings keys
`net.relay` / `net.relayLimit`, fields `relay` / `relayLimit` in `net.getSettings` /
`net.setSettings`, `relvia net set --relay on|off --relay-limit RATE`. Using relays needs no
setting: any friend who relays can connect you. Turning relaying off closes the circuits B
carries.

**Display**
- Friends: `via = "relayed"` and `relayedBy` (the friend relaying). The address column
  reads "Relayed by Bob", and the tooltip explains that the connection is end-to-end
  encrypted but limited by Bob's speed cap. `relvia friends` shows "relayed by Bob".
- `net.status.relay`: whether we relay, the cap, and the circuits we carry now (the two
  friends, bytes, since). Settings ▸ Network shows the switch, the cap and "Relaying for
  N connections now".
- The reason a friend is unreachable mentions relaying: when no online friend relays, "a
  friend you both have could relay for you if they turn on relaying in Settings ▸
  Network".

**Tests**: peer tests on loopback with a test hook that blocks direct dials between A
and C: connect through B, then transfer data over the relayed session; refused when B
doesn't relay, when C doesn't know A, and when B doesn't know C; the relay's circuits are
closed when B turns relaying off; and an upgrade to direct when the block is lifted. Unit
tests for the framed packet conn (deadlines, drops when full, close) and the speed cap.
Docker: `scripts/nat/nat-test.sh RELAY=1` puts both NATed friends behind
`MASQUERADE --random` (symmetric NAT, so the introduction fails) and turns relaying on for
the public friend. They must connect through it and download a file.

**Exit**: two friends who can't connect by any direct method connect through a mutual
friend who relays, download from each other at up to that friend's cap, and switch to a
direct connection by themselves once one becomes possible.

**Status: done (2026-12-18).** Protocol: `RelayRequest` / `RelayOffer` / `RelayAnswer`
(types 56–58), `Reachability.relays` and the Hello feature `relay/1`. Daemon:
`internal/peer/relayconn.go` (the framed `net.PacketConn` over a stream; writes never block
and drop when 256 packets are queued) and `relay.go` (asking, relaying, accepting,
upgrading). `register` takes the relay path; `preferNew` puts direct before relayed;
introductions and dial results check for a *direct* session, so a relayed one doesn't stop
them. Config `[peer] relay` / `relay_limit`, settings `net.relay` / `net.relayLimit`,
`net.status.relay`, `relayedBy` on friends. CLI: `relvia net set --relay on|off --relay-limit
RATE`, a "Relay for friends" line with the circuits in `relvia net`, and "relayed by Bob" in
`relvia friends`. GUI: Settings ▸ Network ▸ Relaying for friends (switch, limit, the
connections relayed now); the Friends page's address column reads "Relayed by Bob", with
tooltips. Docs: `docs/headless.md` suggests an always-on NAS as the relay.
Exit test: `scripts/nat/nat-test.sh RELAY=1` (with `NETEM=15ms`): both NATs are symmetric,
the introduction's punches fail, and A and C connect through B within 10 s; A downloads a
16 MiB file from C through B, intact, in 6 s at a 4 MiB/s cap. The plain NAT run still
connects through an introduction, directly. Peer tests on loopback (direct dials between A
and C blocked by a test hook) cover connecting and carrying streams both ways, relaying
turned on later and turned off (circuits and session close), a relay that doesn't know the
target, a target that doesn't know the requester (no friend request gets in by relay), the
speed cap, upgrading to direct, and `preferNew`; unit tests and a fuzz target cover the
packet conn. Daemon tests cover the settings and their persistence; GUI tests the parsing
and the address text.
Notes:
- Relaying UDP datagrams (QUIC DATAGRAM frames) instead of a stream was rejected: an inner
  Initial packet needs 1200 bytes, which doesn't reliably fit. Over a stream, the inner QUIC
  sees a lossless path; the sender's bounded queue turns congestion into loss, so the inner
  congestion control still backs off.
- A relayed session doesn't wake the friend's dial loop when it registers, so it doesn't try
  a direct connection at once; it tries every 5 min (`relayUpgrade`) and on a network change.
- B's refusal looks the same whether C refused, isn't B's friend or is offline. The timing
  differs (an immediate no vs. C's answer), as for introductions.
- `go test -race` on Windows with Go 1.26.0 now and then panicked inside crypto/tls's TLS 1.3
  handshake (a nil hash in `deriveSecret`) during ordinary direct dials, on the commit before
  this phase too, so not caused by relaying. Go 1.26.12 fixes it: no panic in 40 rounds of
  the peer tests before this phase, or in 5 rounds of the relay tests, where 1.26.0 crashed
  within 3. Use Go 1.26.12 or later on Windows.

### Phase 7 — Polish, hardening, packaging
- Tray, notifications, autostart, settings dialog complete, scheduled limits, sequential mode,
  identity export/import, per-profile window layout.
- Controller tokens in the OS keychain (Windows Credential Manager, Secret Service) instead of
  the GUI's settings.
- Fuzzing, multi-daemon soak tests, a test pass on spinning disks and network drives.
- Packaging: Windows installer (Inno Setup or WiX, bundled Qt via `windeployqt`) with
  components **GUI**, **Daemon** and **Both** (default). "GUI only" installs no daemon, service
  or autostart for it. On Linux the daemon and GUI are **separate packages** (`relvia-daemon`,
  `relvia-gui`), so either can be installed alone; plus an AppImage (Flatpak later) and systemd
  user and system units.
- **NAS/headless packaging**: static daemon tarballs (linux amd64/arm64/armv7), multi-arch
  Docker image, and a short headless setup guide (Docker Compose example, port forwarding,
  pairing, path mapping from Windows and Linux desktops).
- *Optional*: "Fetch to this computer".
- **Exit**: a non-technical friend can install, add a friend, and download a file without
  reading docs. A daemon in Docker on a NAS is set up and controlled from a desktop GUI by
  following the guide.
- **Status: mostly done (2026-12-18).** Left: the test pass on spinning disks and network
  drives, the exit test with real people, Flatpak, and the optional "Fetch to this computer".
  The Windows service (§2b) is built. A real install, upgrade and uninstall work; a second
  Windows user is still to be tried.
  - Transfers: `downloads.setSequential` / *Download in Order* picks a download's chunks in
    order. Alternate speed limits (`altUploadLimit` / `altDownloadLimit`) apply on a weekly
    schedule (`schedule {enabled, from, to, days}`; a window may cross midnight), checked
    every 15 s; `download.settingsChanged` reports `altActive`.
  - Identity: `identity.export` / `identity.import` (PEM-armoured JSON with the key, name,
    friends and blocked keys; encrypted with Argon2id and XChaCha20-Poly1305 unless saved
    without a passphrase). An import keeps the old key file, adds friends and blocks, and
    restarts the daemon in-process with the new identity. CLI `relvia identity export|import`,
    GUI Settings ▸ General.
  - GUI: notification area icon and notifications (downloads, friend requests, friends coming
    online), close to tray, start at sign-in (`--minimized`), stop the local daemon on quit;
    window layout per connection profile; controller tokens in Windows Credential Manager or
    the Secret Service (moved from the settings on first use, kept there if no keychain
    exists; a Secret Service call gives up after 5 s, so a hung keyring can't hold the GUI
    for long, though its unlock prompt is waited for). Settings tabs: General, Transfers (with the schedule), Sharing, Network, Privacy,
    Remote Control, Advanced (data and log folders, log level, a log viewer following `log.tail`,
    versions to copy).
  - Indexing: names never shared (`index.ignore`, `*`/`?` patterns, added to the built-in
    list; changing them rescans every share) and the full rescan interval
    (`index.rescanMinutes`, 0 = never; a share's own interval still wins), via
    `index.getSettings` / `index.setSettings`, `relvia index settings` and Settings ▸ Sharing.
  - Logs: the daemon keeps its last 1000 lines for `log.tail`; `log.setLevel` changes the
    level at once and keeps it (`--log-level` still wins). CLI `relvia log [-n N] [-f]` and
    `relvia log level`. The Go runtime's report of a crash (an unrecovered panic or a fatal
    error) also goes to `crash.log` in the log folder (`debug.SetCrashOutput`), since the GUI
    starts the daemon with no stderr and the Windows release build has no console. The next
    start moves it to `crash.previous.log` and logs a warning naming it.
  - First-run setup: `daemon.status.setupDone`, set by `daemon.setupComplete` (a daemon with
    friends or shares already counts as set up). The GUI's setup wizard asks for the name, the
    download folder with the pre-ticked "Share files you download…", folders to share, shows
    the network check and the friend code, and can go straight to Add Friend. Headless:
    `relvia setup` (asks, or takes `--name`, `--download-dir`, `--share-downloads`, `--share`,
    `--yes`).
  - Hardening: fuzz targets for framed peer messages, LAN beacons, STUN responses, friends'
    folder paths (they must stay inside the download folder), the JSON-RPC server as a remote
    client that hasn't logged in, friend codes and identity backups (`scripts/ci/fuzz.sh`).
    `TestSoak` (`RELVIA_SOAK=<duration>`): four daemons, all friends, download each other's
    files while daemons restart at random; every download must finish intact and no
    goroutines may be left. A 10-minute run passed (1092 downloads, 23 restarts).
  - Packaging (`packaging/`, `scripts/release/`, see `packaging/README.md`): a scratch
    Docker image for amd64/arm64/armv7 (`/config`, `/downloads`, remote control on, Compose
    example), static daemon tarballs, `relvia-daemon` .deb/.rpm with per-user and system
    systemd units, a `relvia-gui` .deb built against the distribution's Qt, an AppImage
    with Qt 6.8 and the daemon (built on Ubuntu 22.04), and an Inno Setup installer (app,
    daemon or both; per-user without administrator rights; start at sign-in; `relvia` on
    PATH). The app icon is rendered from `AppIcon` by `relvia-render-icons`. The headless
    guide is `docs/headless.md`. Each package carries the licenses of what it bundles
    (§16, question 5).
  - Checked: the Docker image runs setup, pairing and remote control; the .debs install on
    a clean Debian 13; the AppImage starts its daemon and the setup wizard on a Debian 12 with
    no Qt; the installer, run silently under Wine, installs each choice, writes the Run and
    PATH entries, and removes them again on uninstall.

### Phase 7b — Update awareness
Nothing tells a user that a newer Relvia exists, or that the NAS they control runs an old one.
GUIs and daemons are updated separately (§2a), and the Phase 7 exit test is about people who
won't go looking.

- **Where releases live.** Public releases are published on GitHub, a mirror of the Forgejo
  repository (§16). Release assets (installer, AppImage, .debs, tarballs) are attached to a
  GitHub release; the Docker image goes to GHCR. Prereleases and drafts are never offered.
- **The manifest.** Clients never call the GitHub API. They fetch a small file from a domain
  we control, so hosting can move without stranding old installs (only DNS changes), there is
  no per-IP API rate limit (60 an hour unauthenticated, shared behind CGNAT), and the format is
  ours:

  ```
  GET https://relvia.drakai.xyz/update/v1.json
  { "version": "1.4.0", "released": "2027-02-01",
    "url": "/releases/1.4.0", "security": false }
  ```

  `v1` is the format version: a later format gets a new path, and the old one stays up. Unknown
  fields are ignored. `version` is `MAJOR.MINOR.PATCH`. `security` marks a release that fixes a
  security problem. `url` is the release's page, resolved against the manifest's URL; it must
  end up on the manifest's own scheme and host, or it is replaced with
  `https://relvia.drakai.xyz/download`. The site's release pages redirect to GitHub, so
  clients only ever link to our domain, and a redirect after the manifest was fetched doesn't
  change which host is allowed. `scripts/release/manifest.sh` writes the manifest, and the
  release workflow (`.github/workflows/release.yml`) uploads it as its very last step, after
  the GitHub release and every file in it are public. The upload is SFTP with a key used
  for nothing else, so it works with a jailed hosting-panel account; it goes to a temporary
  name and is renamed over the old manifest, so readers never see half a file. Details in
  `packaging/README.md`.
- **The daemon checks, the GUI shows.** A NAS daemon has no GUI, and a GUI-only install has no
  daemon of its own, so the one side that always exists does the fetch (new package
  `internal/update`).
  - First check 1–5 minutes after start, then every 24 h ± 2 h. One fetch gives up after
    20 s, within the GUI's 30 s call timeout. A failure retries after 1 h,
    doubling up to 24 h. `If-None-Match` / `If-Modified-Since` with the stored validators.
    The body is read up to 64 KiB, and the parser has a fuzz target.
  - The result is kept in the store (setting `update.state`: latest version, URL, security
    flag, checked-at, validators, last error, when the next check is due), so a restart
    neither forgets it nor checks again early. A due time further off than 26 h means the
    clock went back, and is ignored.
  - A redirect may not go from https to http, and at most 5 are followed.
  - HTTPS with the system's roots. The Docker image is `scratch` and has none, so `relviad`
    imports `golang.org/x/crypto/x509roots/fallback` (pure Go, used only when the system has
    no roots).
  - Builds whose version isn't a plain `MAJOR.MINOR.PATCH` (`0.0.0-dev`, local builds) never
    report an update (they still fetch, so `latest` is shown).
  - The request carries the User-Agent `Relvia/<version>` and nothing else: no identifier, no
    OS, no cookies. The server learns an IP address, the time, the version, and that this IP
    runs Relvia. Unlike STUN (Phase 6b) it does reveal Relvia, which is why it is a choice.
- **Opt-in, asked at setup.** Config `[update] check = true|false`, settings key `update.check`,
  with the same precedence as the other settings. **The default is off.**
  - The setup wizard asks on its network page: "Check once a day whether a newer Relvia is
    available", with a note that this sends the computer's internet address to
    relvia.drakai.xyz and nothing else. `relvia setup` asks too (`--update-check on|off`).
- **Packaging kind.** Release builds stamp `buildinfo.Packaging` with `-X`: `windows` (the
  installer), `appimage`, `docker`, `package` (.deb and .rpm share one build), `archive`
  (tarball or zip); empty for a build from source. The hint then fits the install: "download
  and run the new installer", "pull the new image (docker compose pull…)". Once we run a
  package repository, `package` can say that the package manager will offer it.
- **Control API.** Feature name `update`:
  - `update.status` → `{check, manifestUrl, current, packaging, latest, released, url,
    security, available, checkedAt, error, errorAt, nextCheck}`.
  - `update.setSettings({check})`.
  - `update.checkNow`: fetches at once, even with the daily check off (the user asked).
    Within a minute of the last attempt it returns that result instead. Returns the new
    status.
  - Event `update.changed` (topic `update`).
- **GUI.** It compares the daemon's `latest` with both the daemon's version and its own.
  - A newer release than this GUI or its daemon: a bar at the top of the main window ("Relvia
    1.4.0 is available." **&Download…** opens `url`, **D&ismiss**) and one tray notification
    per version and profile. Dismissing is per version and per profile. A `security` release
    can't be dismissed for good: the bar comes back at every start. With a daemon on this
    computer, one notice covers both (they're installed together) and says how to update
    from the daemon's packaging.
  - A remote daemon older than the latest: "The daemon on “NAS” runs Relvia 1.3.2; 1.4.0 is
    available", with the packaging hint.
  - Without a network check: a daemon newer than the GUI gets a quiet hint in Settings ▸
    General ("This app is older than the daemon it controls").
  - Settings ▸ General ▸ Updates: the checkbox, **&Check Now**, and "Last checked … /
    Couldn't check …: …". A daemon without the `update` feature disables the section with a
    hint.
- **Friends' versions.** Hello carries `client_version` (Phase 7 hardening), so this needs no
  network request and works with the check off. In the Friends list, a friend running a newer
  release than ours gets a small mark, with "Alice runs Relvia 1.4.0; you have 1.3.2" in the
  tooltip. A friend's claim isn't authenticated, so it never links anywhere and never raises
  a notification.
- **CLI.** `relvia update` (status), `relvia update check`, `relvia update on|off`.
  `relvia status` adds a line when an update is available. `relvia setup` asks (default no).
- **Not now:** downloading or installing updates. That needs signed builds and a signed
  manifest (see the signed installer in REVIEW.md), and is a separate phase. A prerelease
  channel can be added later as `update.channel`, with a new feature name.
- **Tests:** an `httptest` manifest server (new version, same version, 304, 500, oversized
  body, bad JSON, foreign `url`); scheduling and backoff on a fake clock; the setting's
  precedence; version comparison table (dev builds, prerelease tags); GUI banner and dismissal
  against `FakeDaemon`; the end-to-end test points the daemon at a local server through a
  test-only override (`RELVIA_UPDATE_URL`, honoured only in builds without a release version).
- **Status: done except publishing (2026-12-19).** Daemon: `internal/update` (manifest parser
  with a fuzz target, version comparison, the checker and its schedule), the `update.*`
  methods and event, `[update] check`, `buildinfo.Packaging` stamped by every release build,
  the CA roots fallback, and the CLI (`relvia update`, the `relvia status` line, `relvia setup
  --update-check`). GUI: `UpdateService`, `UpdateNotice` and `ReleaseVersion` in
  `relvia_client` (`client/Updates.h`), the `UpdateBar` above the main window with its tray
  notification, the question on the setup wizard's network page (unticked), Settings ▸
  General ▸ Updates, and the mark for friends on a newer release (`tst_updates`, including a
  real daemon reading a local manifest). Releases: `.github/workflows/release.yml` builds
  every package, publishes the GitHub release, then the manifest. Site: nginx serves
  `/update/v1.json` (`Cache-Control: no-cache`, so the daemon's conditional GET revalidates)
  and redirects `/download` and `/releases/<version>` to GitHub with a 302, so the targets can
  move later. Checked with v0.0.3, the first release whose manifest the workflow published.

---

## 14. Testing strategy

- **Unit**: friend codes, hashing and root computation, tokenizer/ranking (table-driven), chunk
  scheduler (deterministic simulated clock), filename sanitization per OS.
- **Integration**: spin up N in-process daemons on loopback with distinct data dirs and drive them
  via the control API. Scenarios: befriend/remove, sync, search, single and multi-source download,
  restart mid-download, corrupt peer, permission enforcement, remote pairing (good code, wrong
  code, expired code, revoked controller, friend key used on the control port).
- **Path mapping**: table-driven tests of the translation engine (Windows↔Linux daemon/GUI
  combinations, UNC paths, drive letters, case, Unicode).
- **Network simulation**: per-peer rate limits, latency and loss injected in a test transport
  wrapper.
- **Fuzzing**: protobuf decoding, friend code parsing, JSON-RPC parsing.
- **GUI**: Qt Test for models, plus manual test checklists per release on Windows 11 and on
  a KDE and a GNOME desktop.

---

## 15. Risks and mitigations

| Risk | Mitigation |
|---|---|
| NAT traversal fails for some users (CGNAT, symmetric NAT) | Layered approach (§5), clear diagnostics, relay through a mutual friend (Phase 6c). |
| UDP blocked on some networks | Optional TCP+TLS fallback transport later; the protocol is transport-agnostic above the stream layer. |
| Two toolchains (Go + C++/Qt) complicate builds | Separate build systems, a single CI matrix, the daemon shipped as a sidecar binary, JSON-RPC as the only coupling. Go's cross-compilation keeps the daemon side simple. |
| Remote control exposes an attack surface | Off by default, TLS with a pinned certificate plus per-controller tokens, single-use pairing codes, rate limits, a VPN recommended for WAN access. |
| Path mappings misconfigured (wrong file opened, or not found) | "Test mapping" check in the GUI; Open/Show actions disabled with a clear tooltip when no mapping applies. |
| NAS platform diversity (old kernels, odd architectures, Docker-only systems) | Static Go binaries for amd64/arm64/armv7, an official Docker image, and documented volume/port setup. |
| Very large shares (millions of files) | SQLite indexes, incremental deltas, streaming snapshot transfer, memory budget tests in Phase 3. |
| Hashing makes machines sluggish | Low I/O and CPU priority, per-volume limits, pause control. |
| Qt licensing | LGPL with dynamic linking; no commercial Qt modules used. |

---

## 16. Open questions for the project owner

1. ~~Stack~~ **Decided:** Go daemon + C++/Qt 6 Widgets GUI.
2. ~~Friend requests~~ **Decided:** build it, **on by default**, with rate limiting and Block.
   Revisit (e.g. a time-limited "accepting requests" window) if spam becomes a problem.
   **Update (2026-12-19):** the pending list now has a per-network limit, eviction when full,
   expiry and Reject All (§4), so a stranger can no longer fill it for good.
3. ~~Auto-share completed downloads~~ **Decided:** the download folder is always a regular,
   indexed share; a pre-ticked first-run checkbox chooses whether all friends or nobody can
   see it (§8).
4. ~~Relay through friends~~ **Decided:** stretch goal after v1. The protocol leaves room for it
   (feature flag in `Hello`, reserved message types). Phase 6 diagnostics must identify CGNAT and
   symmetric NAT precisely, so real deployment data decides whether to build it.
   **Update (2026-12-18):** friends hit connection problems in practice (as with RetroShare),
   so relaying was moved forward as Phase 6c.
5. ~~License~~ **Decided:** **GPL-3.0-or-later**, copyright "DrakiaXYZ". `LICENSE` file at the repo
   root, SPDX headers (`SPDX-License-Identifier: GPL-3.0-or-later`) in source files, Qt's LGPL
   notice and third-party licenses bundled in every package. They are generated at build time
   by `daemon/tools/notices` rather than `go-licenses`: Go modules from `go list` for each
   target, Qt's components from the SBOM Qt 6.8+ installs, and the build fails rather than
   leave something out (`packaging/README.md`, "Third-party licenses"). About Relvia names Qt
   and links to the licenses folder.
6. ~~Version control~~ **Decided:** git, remote `origin` = `ssh://git@git.drakia.xyz/Relvia/relvia.git`
   (self-hosted Forgejo). How commits are made is in [AGENTS.md](AGENTS.md).
7. ~~Public distribution~~ **Decided (2026-12-19):** releases on GitHub (a mirror of the
   Forgejo repository; Docker image on GHCR), which covers hosting and downloads for free.
   Development stays on Forgejo; CI and releases run on GitHub Actions
   (`.github/workflows/`). Clients learn about releases from a manifest on
   `relvia.drakai.xyz`, never from the GitHub API, so hosting can move (Phase 7b).
