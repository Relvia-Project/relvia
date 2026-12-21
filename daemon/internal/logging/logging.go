// SPDX-License-Identifier: GPL-3.0-or-later

// Package logging sets up the daemon's structured logger.
package logging

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"

	"gopkg.in/natefinch/lumberjack.v2"
)

// Options configure Setup.
type Options struct {
	Level  slog.Level
	LogDir string // rotating file relviad.log is written here
	Stderr bool   // also log to stderr (foreground runs)
}

// Log is a running logger: its level can change, and its recent lines are
// kept for log.tail.
type Log struct {
	*slog.Logger
	Level *slog.LevelVar
	Tail  *Ring
	file  io.Closer
}

// Close closes the log file.
func (l *Log) Close() error { return l.file.Close() }

// Setup returns a logger writing to a rotating file (and optionally
// stderr), keeping its last lines in memory.
func Setup(o Options) *Log {
	file := &lumberjack.Logger{
		Filename:   filepath.Join(o.LogDir, "relviad.log"),
		MaxSize:    10, // MiB
		MaxBackups: 5,
		Compress:   true,
	}
	ring := NewRing(RingLines)
	ws := []io.Writer{file, ring}
	if o.Stderr {
		ws = append(ws, os.Stderr)
	}
	level := new(slog.LevelVar)
	level.Set(o.Level)
	h := slog.NewTextHandler(io.MultiWriter(ws...), &slog.HandlerOptions{Level: level})
	return &Log{Logger: slog.New(h), Level: level, Tail: ring, file: file}
}

// CrashFile, in the log folder, receives the Go runtime's report of a crash
// (an unrecovered panic or a fatal error). The runtime writes it only to
// stderr otherwise, which goes nowhere when the GUI, the service manager or
// sign-in started the daemon.
const CrashFile = "crash.log"

// PreviousCrashFile keeps the last crash report once the daemon starts again.
const PreviousCrashFile = "crash.previous.log"

// CaptureCrashes makes the runtime write crash reports to dir/CrashFile as
// well as stderr, for the rest of the process. A report left by the previous
// run is first moved to PreviousCrashFile; previous names the file holding
// it, or is empty if the previous run didn't crash. If the report can't be
// moved, it stays in CrashFile and a new one is appended.
func CaptureCrashes(dir string) (previous string, err error) {
	path := filepath.Join(dir, CrashFile)
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	var moveErr error
	if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
		previous = filepath.Join(dir, PreviousCrashFile)
		if moveErr = os.Rename(path, previous); moveErr != nil {
			previous = path
			flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return previous, errors.Join(moveErr, err)
	}
	// SetCrashOutput keeps its own duplicate of the file.
	defer f.Close()
	return previous, errors.Join(moveErr, debug.SetCrashOutput(f, debug.CrashOptions{}))
}

// RingLines is how many lines a log's Ring keeps.
const RingLines = 1000

// maxLine caps one kept line.
const maxLine = 4096

// Line is one kept log line; Seq counts lines since the daemon started,
// from 1.
type Line struct {
	Seq  int64
	Text string
}

// Ring keeps the last lines written to it.
type Ring struct {
	mu      sync.Mutex
	lines   []Line
	size    int
	next    int64
	partial []byte
}

// NewRing keeps at most n lines.
func NewRing(n int) *Ring { return &Ring{size: n, next: 1} }

// Write splits p into lines (slog writes one record per call).
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data := append(r.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := data[:i]
		if len(line) > maxLine {
			line = line[:maxLine]
		}
		r.lines = append(r.lines, Line{Seq: r.next, Text: string(bytes.TrimRight(line, "\r"))})
		r.next++
		if len(r.lines) > r.size {
			r.lines = append(r.lines[:0], r.lines[len(r.lines)-r.size:]...)
		}
		data = data[i+1:]
	}
	if len(data) > maxLine {
		data = data[:maxLine]
	}
	r.partial = append([]byte(nil), data...)
	return len(p), nil
}

// After returns up to max kept lines after seq (the newest if there are
// more), and the sequence number to ask from next.
func (r *Ring) After(seq int64, max int) ([]Line, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Line
	for _, l := range r.lines {
		if l.Seq > seq {
			out = append(out, l)
		}
	}
	if max > 0 && len(out) > max {
		out = out[len(out)-max:]
	}
	return append([]Line(nil), out...), r.next - 1
}
