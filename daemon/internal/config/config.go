// SPDX-License-Identifier: GPL-3.0-or-later

// Package config resolves daemon locations and loads config.toml.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the daemon configuration file. Settings that the GUI changes at
// runtime will live in the database; this file holds what a headless install
// needs before any GUI has connected.
type Config struct {
	Log       LogConfig       `toml:"log"`
	Control   ControlConfig   `toml:"control"`
	Peer      PeerConfig      `toml:"peer"`
	Index     IndexConfig     `toml:"index"`
	Transfers TransfersConfig `toml:"transfers"`
	Update    UpdateConfig    `toml:"update"`
}

// UpdateConfig controls the update check. The GUI's setting, once
// changed, takes precedence.
type UpdateConfig struct {
	// Check fetches a small file from relvia.drakai.xyz once a day to learn
	// whether a newer Relvia exists (default false).
	Check *bool `toml:"check"`
}

// TransfersConfig controls downloads. The GUI's settings, once changed,
// take precedence.
type TransfersConfig struct {
	// DownloadDir is the initial download folder (default: Downloads/Relvia
	// in the user's home folder).
	DownloadDir string `toml:"download_dir"`
	// ShareDownloads makes the download folder visible to all friends
	// (default true); otherwise it's indexed but shared with nobody.
	ShareDownloads *bool `toml:"share_downloads"`
}

// IndexConfig controls share scanning.
type IndexConfig struct {
	// RescanInterval is how often every share is fully rescanned as a
	// safety net for missed filesystem events, as a Go duration ("6h").
	// "0" turns periodic rescans off.
	RescanInterval string `toml:"rescan_interval"`
	// Ignore adds file and folder name patterns (glob, case-insensitive)
	// that are never shared.
	Ignore []string `toml:"ignore"`
	// MaxWatches caps how many folders are watched for changes on Linux
	// (one inotify watch each). 0 = half the system's per-user limit. A
	// share that doesn't fit isn't watched and relies on rescans.
	MaxWatches int `toml:"max_watches"`
}

// DefaultRescanInterval is the default periodic full-rescan interval.
const DefaultRescanInterval = "6h"

// LogConfig controls daemon logging.
type LogConfig struct {
	// Level is one of debug, info, warn, error.
	Level string `toml:"level"`
}

// ControlConfig controls the local JSON-RPC control endpoint.
type ControlConfig struct {
	// Endpoint overrides the local control endpoint (named pipe name on
	// Windows, socket path elsewhere). Empty means the platform default.
	Endpoint string `toml:"endpoint"`
}

// PeerConfig controls the friend-to-friend network endpoint.
type PeerConfig struct {
	// Listen is the UDP address friends connect to, e.g. ":47530".
	Listen string `toml:"listen"`
	// Addresses are put in the friend code before the detected ones: a
	// DDNS host name or a forwarded public address, as "host:port".
	Addresses []string `toml:"addresses"`
	// PortMapping asks the router to forward the port by UPnP, PCP or
	// NAT-PMP (default true).
	PortMapping *bool `toml:"port_mapping"`
	// LANDiscovery finds friends on the local network by multicast
	// (default true).
	LANDiscovery *bool `toml:"lan_discovery"`
	// Introductions lets mutual friends introduce you to friends you can't
	// reach directly, and you them (default true).
	Introductions *bool `toml:"introductions"`
	// STUN asks public STUN servers for our internet address and port
	// (default true). STUNServers replaces the default servers, as
	// "host:port".
	STUN        *bool    `toml:"stun"`
	STUNServers []string `toml:"stun_servers"`
	// Relay carries connections between friends who can't reach each other
	// any other way (default false), within RelayLimit bytes per second
	// over all of them (default 1 MiB/s; 0: no cap).
	Relay      *bool  `toml:"relay"`
	RelayLimit *int64 `toml:"relay_limit"`
}

// DefaultPeerListen is the default peer address (UDP, all interfaces).
const DefaultPeerListen = ":47530"

// Default returns the built-in defaults.
func Default() Config {
	return Config{Log: LogConfig{Level: "info"}, Peer: PeerConfig{Listen: DefaultPeerListen},
		Index: IndexConfig{RescanInterval: DefaultRescanInterval}}
}

const defaultFile = `# Relvia daemon configuration.
# Most settings are managed from the GUI (or the "relvia" CLI); this file holds
# what the daemon needs before any GUI connects.

[log]
# debug, info, warn or error
level = "info"

[control]
# Local control endpoint for the GUI/CLI. Leave empty for the platform default
# (named pipe \\.\pipe\relvia-<user> on Windows,
#  $XDG_RUNTIME_DIR/relvia/daemon.sock on Linux).
endpoint = ""

[peer]
# Once changed in the GUI (Settings > Network) or with "relvia net set", the
# settings below are kept in the daemon's database and this section is
# ignored for them.
# UDP address friends connect to. Forward this port on your router if
# friends outside your network can't reach you.
listen = ":47530"
# Extra addresses to put in your friend code, before the detected ones,
# e.g. a dynamic DNS name or your router's public address:
# addresses = ["myhost.ddns.net:47530"]
# Ask the router to forward the port automatically (UPnP, PCP, NAT-PMP).
# port_mapping = true
# Find friends on the local network (UDP multicast on port 47532).
# lan_discovery = true
# Let friends you both know introduce you when you can't reach each other
# directly, and introduce your friends to each other.
# introductions = true
# Ask public STUN servers which internet address and port they see this
# daemon at. They learn your IP address, nothing else.
# stun = true
# stun_servers = ["stun.l.google.com:19302", "stun.cloudflare.com:3478"]
# Relay connections between friends of yours who can't reach each other any
# other way. The traffic stays encrypted end to end; you see only how much
# passes. relay_limit caps it, in bytes per second over all of them (0: no cap).
# relay = false
# relay_limit = 1048576

[index]
# How often shares are fully rescanned in case filesystem events were missed
# (network drives, watcher overflows). "0" turns it off.
rescan_interval = "6h"
# Extra file/folder name patterns never to share (dotfiles, hidden/system
# files and partial downloads are always skipped):
# ignore = ["*.nfo", "Sample"]
# Linux: most folders to watch for changes (0 = half the system limit,
# fs.inotify.max_user_watches). Shares that don't fit rely on rescans.
# max_watches = 0

[transfers]
# Where downloads go (default: Downloads/Relvia in your home folder). The
# folder is always indexed, so finished downloads count as files you have.
# download_dir = "/srv/relvia/downloads"
# Let all friends see the download folder (true) or nobody (false).
# share_downloads = true

[update]
# Check once a day whether a newer Relvia is available, by fetching a small
# file from relvia.drakai.xyz. That site learns your IP address and Relvia
# version, nothing else. Nothing is downloaded or installed. Once changed in
# the GUI or with "relvia update on|off", this is ignored.
# check = false
`

// Load reads the config file at path. If it does not exist, a commented
// default file is written and the defaults returned. Unknown keys are
// reported through warn so typos don't go unnoticed.
func Load(path string, warn func(msg string, args ...any)) (Config, error) {
	cfg := Default()
	md, err := toml.DecodeFile(path, &cfg)
	if errors.Is(err, fs.ErrNotExist) {
		if werr := os.WriteFile(path, []byte(defaultFile), 0o600); werr != nil {
			return cfg, fmt.Errorf("write default config: %w", werr)
		}
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	if warn != nil {
		for _, k := range md.Undecoded() {
			warn("unknown config key ignored", "key", k.String(), "file", path)
		}
	}
	if _, err := ParseLevel(cfg.Log.Level); err != nil {
		return cfg, fmt.Errorf("%s: log.level: %w", path, err)
	}
	return cfg, nil
}

// ParseLevel converts a level name to a slog level.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("unknown log level %q (want debug, info, warn or error)", s)
}
