// SPDX-License-Identifier: GPL-3.0-or-later

// Package logging sets up the daemon's structured logger.
package logging

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"gopkg.in/natefinch/lumberjack.v2"
)

// Options configure Setup.
type Options struct {
	Level  slog.Level
	LogDir string // rotating file relviad.log is written here
	Stderr bool   // also log to stderr (foreground runs)
}

// Setup returns a logger writing to a rotating file (and optionally stderr),
// plus a closer for the file.
func Setup(o Options) (*slog.Logger, io.Closer) {
	file := &lumberjack.Logger{
		Filename:   filepath.Join(o.LogDir, "relviad.log"),
		MaxSize:    10, // MiB
		MaxBackups: 5,
		Compress:   true,
	}
	var w io.Writer = file
	if o.Stderr {
		w = io.MultiWriter(file, os.Stderr)
	}
	h := slog.NewTextHandler(w, &slog.HandlerOptions{Level: o.Level})
	return slog.New(h), file
}
