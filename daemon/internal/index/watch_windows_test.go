// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsRecursiveWatch(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b", "c"), 0o755)
	b, err := newBackend(slog.New(slog.DiscardHandler), 0)
	if err != nil {
		t.Fatal(err)
	}
	b.addShare(1, root)
	defer b.close()
	time.Sleep(100 * time.Millisecond) // let the first read be queued

	wait := func(what string, match func(event) bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-b.events():
				if match(ev) {
					return
				}
			case <-deadline:
				t.Fatalf("no event for %s", what)
			}
		}
	}

	deep := filepath.Join(root, "a", "b", "c", "f.txt")
	os.WriteFile(deep, []byte("x"), 0o644)
	wait("deep file", func(ev event) bool { return ev.shareID == 1 && ev.path == deep })

	// Folders with subfolders can be renamed while watched.
	if err := os.Rename(filepath.Join(root, "a"), filepath.Join(root, "renamed")); err != nil {
		t.Fatalf("rename under watch: %v", err)
	}
	wait("rename", func(ev event) bool { return ev.removed && ev.path == filepath.Join(root, "a") })

	start := time.Now()
	b.removeShare(1)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("removeShare took %v", d)
	}
}
