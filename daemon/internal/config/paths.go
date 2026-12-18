// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// HomeEnv overrides every daemon location with a single directory. Useful
// for headless/NAS installs (Docker /config volume) and for running several
// test daemons side by side.
const HomeEnv = "RELVIA_HOME"

// Paths are the on-disk locations used by the daemon.
type Paths struct {
	// Overridden is true when the locations come from --home / RELVIA_HOME
	// instead of the platform defaults.
	Overridden bool

	ConfigDir string // config.toml
	DataDir   string // identity key, database, lock file
	LogDir    string // rotating log files
}

// ConfigFile is the path of the main configuration file.
func (p Paths) ConfigFile() string { return filepath.Join(p.ConfigDir, "config.toml") }

// LockFile is the path of the single-instance lock.
func (p Paths) LockFile() string { return filepath.Join(p.DataDir, "relviad.lock") }

// ResolvePaths returns the daemon locations. home (from --home) takes
// precedence over RELVIA_HOME, which takes precedence over platform defaults.
func ResolvePaths(home string) (Paths, error) {
	if home == "" {
		home = os.Getenv(HomeEnv)
	}
	if home != "" {
		abs, err := filepath.Abs(home)
		if err != nil {
			return Paths{}, fmt.Errorf("resolve home %q: %w", home, err)
		}
		return Paths{
			Overridden: true,
			ConfigDir:  abs,
			DataDir:    abs,
			LogDir:     filepath.Join(abs, "logs"),
		}, nil
	}
	if runtime.GOOS == "windows" {
		return windowsPaths()
	}
	return xdgPaths()
}

func windowsPaths() (Paths, error) {
	roaming := os.Getenv("APPDATA")
	local := os.Getenv("LOCALAPPDATA")
	if roaming == "" || local == "" {
		return Paths{}, errors.New("APPDATA/LOCALAPPDATA not set; use --home or " + HomeEnv)
	}
	dir := filepath.Join(roaming, "Relvia")
	return Paths{
		ConfigDir: dir,
		DataDir:   dir,
		LogDir:    filepath.Join(local, "Relvia", "logs"),
	}, nil
}

func xdgPaths() (Paths, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("find home directory (use --home or %s): %w", HomeEnv, err)
	}
	xdg := func(env, fallback string) string {
		// The XDG spec says relative values must be ignored.
		if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(userHome, fallback)
	}
	return Paths{
		ConfigDir: filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "relvia"),
		DataDir:   filepath.Join(xdg("XDG_DATA_HOME", filepath.Join(".local", "share")), "relvia"),
		LogDir:    filepath.Join(xdg("XDG_STATE_HOME", filepath.Join(".local", "state")), "relvia", "logs"),
	}, nil
}

// EnsureDirs creates all directories, private to the current user.
func (p Paths) EnsureDirs() error {
	for _, d := range []string{p.ConfigDir, p.DataDir, p.LogDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	return nil
}
