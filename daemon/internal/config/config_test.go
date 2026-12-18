// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestResolvePathsOverride(t *testing.T) {
	home := t.TempDir()
	p, err := ResolvePaths(home)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Overridden || p.DataDir != home || p.ConfigDir != home || p.LogDir != filepath.Join(home, "logs") {
		t.Fatalf("unexpected paths: %+v", p)
	}
}

func TestResolvePathsEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv(HomeEnv, home)
	p, err := ResolvePaths("")
	if err != nil {
		t.Fatal(err)
	}
	if p.DataDir != home {
		t.Fatalf("RELVIA_HOME ignored: %+v", p)
	}
	// An explicit flag wins over the environment.
	other := t.TempDir()
	p, err = ResolvePaths(other)
	if err != nil {
		t.Fatal(err)
	}
	if p.DataDir != other {
		t.Fatalf("--home did not override RELVIA_HOME: %+v", p)
	}
}

func TestLoadWritesDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := Load(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("got %+v, want defaults", cfg)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("default config not written: %v", err)
	}
	// The written file must parse back to the defaults.
	cfg, err = Load(path, func(msg string, args ...any) { t.Errorf("unexpected warning: %s %v", msg, args) })
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("round trip: got %+v", cfg)
	}
}

func TestLoadUnknownKeyAndBadLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[log]\nlevel = \"debug\"\nlevle = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var warned []any
	cfg, err := Load(path, func(msg string, args ...any) { warned = append(warned, args...) })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Log.Level != "debug" || len(warned) == 0 {
		t.Fatalf("cfg=%+v warned=%v", cfg, warned)
	}

	if err := os.WriteFile(path, []byte("[log]\nlevel = \"loud\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, nil); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}
