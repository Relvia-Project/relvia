// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows && !darwin

package index

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestWatchBudget(t *testing.T) {
	b, err := newBackend(slog.New(slog.DiscardHandler), 3)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	nb := b.(*notifyBackend)
	root := t.TempDir()
	small := filepath.Join(root, "small")
	os.MkdirAll(small, 0o755)
	b.addDir(1, small)
	for i := range 4 {
		d := filepath.Join(root, "big", string(rune('a'+i)))
		os.MkdirAll(d, 0o755)
		b.addDir(2, d)
	}
	if st := b.state(2); st != WatchTooManyFolders {
		t.Fatalf("share over budget: state %q", st)
	}
	if st := b.state(1); st != "" {
		t.Fatalf("share within budget: state %q", st)
	}
	nb.mu.Lock()
	n := len(nb.dirs)
	nb.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d folders still watched; the dropped share's watches should be freed", n)
	}
	// Removing the share resets its state.
	b.removeShare(2)
	if st := b.state(2); st != "" {
		t.Fatalf("after removal: state %q", st)
	}
}
