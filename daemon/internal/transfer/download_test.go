// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
	"git.drakia.xyz/Relvia/slop/daemon/internal/index"
	"git.drakia.xyz/Relvia/slop/daemon/internal/store"
)

// TestPartNamesOfDuplicates: identical files in one Add get numbered part
// files, and a big batch of them doesn't take quadratic time.
func TestPartNamesOfDuplicates(t *testing.T) {
	n := newNode(t)
	root := index.RootHash(0, nil)
	reqs := make([]Request, 20_000)
	for i := range reqs {
		reqs[i] = Request{RootHash: root, Name: "empty.txt", Dir: n.dir, PartDir: n.dir, Source: n.id.ID}
	}
	dls, err := n.m.Add(context.Background(), nil, reqs)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(n.dir, hex.EncodeToString(root))
	for i, want := range map[int]string{0: base + ".part", 1: base + "-2.part", 19_999: base + "-20000.part"} {
		if dls[i].PartPath != want {
			t.Errorf("part %d: %s, want %s", i, dls[i].PartPath, want)
		}
	}
}

// TestConcurrentAddsOfSameContent: Adds of the same file at the same time
// get different part files.
func TestConcurrentAddsOfSameContent(t *testing.T) {
	n := newNode(t)
	// Not empty, and from a friend who isn't online: they stay queued.
	root := make([]byte, index.HashSize)
	root[0] = 1
	req := Request{RootHash: root, Size: 1 << 20, Name: "f", Dir: n.dir, PartDir: n.dir, Source: identity.PeerID{9}}
	const adds = 16
	parts := make([]string, adds)
	var wg sync.WaitGroup
	for i := range adds {
		wg.Go(func() {
			dls, err := n.m.Add(context.Background(), nil, []Request{req})
			if err != nil {
				t.Error(err)
				return
			}
			parts[i] = dls[0].PartPath
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, p := range parts {
		if seen[p] {
			t.Fatalf("two downloads share the part file %s", p)
		}
		seen[p] = true
	}
}

// TestMoveNeverReplaces: moving a finished download to a name that was
// taken meanwhile fails with fs.ErrExist and leaves both files alone.
func TestMoveNeverReplaces(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	check := func(p, want string) {
		t.Helper()
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v; want %q", filepath.Base(p), got, err, want)
		}
	}

	part, dest := write("a.part", "download"), write("a.txt", "the user's")
	if err := renameNoReplace(part, dest); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("rename onto an existing file: %v, want fs.ErrExist", err)
	}
	check(part, "download")
	check(dest, "the user's")
	if err := moveTo(store.Download{PartPath: part, Size: 8}, dest); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("moveTo an existing file: %v, want fs.ErrExist", err)
	}
	if err := moveTo(store.Download{Size: 0}, dest); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("moveTo (empty file) an existing file: %v, want fs.ErrExist", err)
	}
	check(part, "download")
	check(dest, "the user's")

	free := filepath.Join(dir, "b.txt")
	if err := renameNoReplace(part, free); err != nil {
		t.Fatal(err)
	}
	check(free, "download")
	if _, err := os.Stat(part); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("part file still there: %v", err)
	}
}

// TestWakeTimerNotMultiplied: schedule passes made while a download backs
// off share one timer, moved only to bring it earlier, and rearmed once it
// has fired.
func TestWakeTimerNotMultiplied(t *testing.T) {
	m := &Manager{wake: make(chan struct{}, 1)}
	now := time.Now()
	m.wakeIn(now, time.Hour)
	first := m.wakeTimer
	defer func() { m.wakeTimer.Stop() }()
	for i := 0; i < 100; i++ {
		m.wakeIn(now, time.Hour+time.Duration(i)*time.Second)
	}
	if m.wakeTimer != first || !m.wakeAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("later deadlines moved the timer: wakeAt %v", m.wakeAt.Sub(now))
	}
	m.wakeIn(now, 10*time.Millisecond)
	if m.wakeTimer != first || !m.wakeAt.Equal(now.Add(10*time.Millisecond)) {
		t.Fatalf("an earlier deadline didn't move the timer: wakeAt %v", m.wakeAt.Sub(now))
	}
	select {
	case <-m.wake:
	case <-time.After(5 * time.Second):
		t.Fatal("the timer didn't wake the scheduler")
	}
	// It fired: a later deadline rearms it.
	later := time.Now()
	m.wakeIn(later, 10*time.Millisecond)
	if m.wakeTimer != first || !m.wakeAt.Equal(later.Add(10*time.Millisecond)) {
		t.Fatal("the fired timer wasn't rearmed")
	}
	select {
	case <-m.wake:
	case <-time.After(5 * time.Second):
		t.Fatal("the rearmed timer didn't wake the scheduler")
	}
}
