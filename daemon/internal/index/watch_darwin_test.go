// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo

package index

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func macWatch(t *testing.T, root string) (b *macBackend, wait func(what string, match func(event) bool)) {
	t.Helper()
	nb, err := newBackend(slog.New(slog.DiscardHandler), 0)
	if err != nil {
		t.Fatal(err)
	}
	b = nb.(*macBackend)
	b.retry = 100 * time.Millisecond
	b.addShare(1, root)
	t.Cleanup(b.close)
	time.Sleep(500 * time.Millisecond) // let the stream start
	return b, func(what string, match func(event) bool) {
		t.Helper()
		deadline := time.After(15 * time.Second)
		for {
			select {
			case ev := <-b.events():
				if ev.shareID == 1 && match(ev) {
					return
				}
			case <-deadline:
				t.Fatalf("no event for %s", what)
			}
		}
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMacRecursiveWatch(t *testing.T) {
	// The share is reached through a symlink, and events come back under
	// the path it was added with.
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "real", "a", "b", "c"), 0o755)
	root := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "real"), root); err != nil {
		t.Fatal(err)
	}
	b, wait := macWatch(t, root)

	deep := filepath.Join(root, "a", "b", "c", "f.txt")
	write(t, deep, "x")
	wait("deep file", func(ev event) bool { return ev.path == deep && !ev.removed })

	if err := os.Rename(filepath.Join(root, "a"), filepath.Join(root, "renamed")); err != nil {
		t.Fatal(err)
	}
	// Both names, in either order.
	var from, to bool
	wait("rename", func(ev event) bool {
		from = from || ev.removed && ev.path == filepath.Join(root, "a")
		to = to || !ev.removed && ev.path == filepath.Join(root, "renamed")
		return from && to
	})

	moved := filepath.Join(root, "renamed", "b", "c", "f.txt")
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	wait("removal", func(ev event) bool { return ev.removed && ev.path == moved })

	start := time.Now()
	b.removeShare(1)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("removeShare took %v", d)
	}
}

// A share added with other letter case than on disk is still followed.
func TestMacWatchLetterCase(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "Films"), 0o755)
	root := filepath.Join(dir, "films")
	if _, err := os.Stat(root); err != nil {
		t.Skip("the file system is case-sensitive")
	}
	_, wait := macWatch(t, root)
	f := filepath.Join(root, "f.txt")
	write(t, f, "x")
	wait("file", func(ev event) bool { return ev.path == f })
}

// A share that goes away is reported as not watched, and followed again
// (after a rescan) once it's back.
func TestMacWatchRootReturns(t *testing.T) {
	dir := t.TempDir()
	root, away := filepath.Join(dir, "share"), filepath.Join(dir, "away")
	os.Mkdir(root, 0o755)
	b, wait := macWatch(t, root)
	if err := os.Rename(root, away); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); b.state(1) != WatchUnavailable; time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 15*time.Second {
			t.Fatal("still counts as watched without its root")
		}
	}
	if err := os.Rename(away, root); err != nil {
		t.Fatal(err)
	}
	wait("rescan", func(ev event) bool { return ev.overflow })
	if st := b.state(1); st != "" {
		t.Fatalf("state %q after the share came back", st)
	}
	time.Sleep(500 * time.Millisecond)
	f := filepath.Join(root, "f.txt")
	write(t, f, "x")
	wait("file", func(ev event) bool { return ev.path == f })
}

// Stopping doesn't wait for a Watcher that has stopped reading events.
func TestMacWatchStopsWhileBusy(t *testing.T) {
	root := t.TempDir()
	b, _ := macWatch(t, root)
	for i := range 2 * cap(b.ev) {
		write(t, filepath.Join(root, time.Duration(i).String()), "x")
	}
	for start := time.Now(); len(b.ev) < cap(b.ev); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 15*time.Second {
			t.Fatalf("only %d events", len(b.ev))
		}
	}
	done := make(chan struct{})
	go func() { b.removeShare(1); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("removeShare hangs")
	}
}
