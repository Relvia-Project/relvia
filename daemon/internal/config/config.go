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
	Log     LogConfig     `toml:"log"`
	Control ControlConfig `toml:"control"`
}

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

// Default returns the built-in defaults.
func Default() Config {
	return Config{Log: LogConfig{Level: "info"}}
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
