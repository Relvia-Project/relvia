// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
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

// checkContentIndex fails unless byKey holds every download exactly once,
// under its content.
func checkContentIndex(t *testing.T, m *Manager) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, js := range m.byKey {
		if len(js) == 0 {
			t.Errorf("empty entry for %x", k.Hash[:4])
		}
		for _, j := range js {
			if m.jobs[j.rec.ID] != j || j.key() != k {
				t.Errorf("download %d indexed wrongly", j.rec.ID)
			}
		}
		n += len(js)
	}
	if n != len(m.jobs) {
		t.Errorf("index has %d downloads, the list %d", n, len(m.jobs))
	}
}

// TestContentIndex: downloads are found by content through an index that
// follows adds, moves, cancels and restarts, and the first in the queue
// is the one reported.
func TestContentIndex(t *testing.T) {
	n := newNode(t)
	key := func(b byte) ContentKey {
		var k ContentKey
		k.Hash[0], k.Size = b, 1<<20
		return k
	}
	add := func(b byte) int64 {
		k := key(b)
		// From a friend who isn't online: they stay queued.
		dls, err := n.m.Add(context.Background(), nil, []Request{{RootHash: k.Hash[:], Size: k.Size,
			Name: "f", Dir: n.dir, PartDir: n.dir, Source: identity.PeerID{9}}})
		if err != nil {
			t.Fatal(err)
		}
		return dls[0].ID
	}
	first, second, other := add(1), add(1), add(2)
	checkContentIndex(t, n.m)
	found := func(b byte) int64 {
		t.Helper()
		return n.m.Unfinished([]ContentKey{key(b), key(b)})[key(b)].ID
	}
	if found(1) != first || found(2) != other || found(3) != 0 {
		t.Fatalf("found %d, %d, %d", found(1), found(2), found(3))
	}
	if err := n.m.Move([]int64{second}, "top"); err != nil {
		t.Fatal(err)
	}
	if found(1) != second {
		t.Fatalf("after moving the second up: %d", found(1))
	}
	if err := n.m.Cancel([]int64{second}, false); err != nil {
		t.Fatal(err)
	}
	checkContentIndex(t, n.m)
	if found(1) != first {
		t.Fatalf("after cancelling the second: %d", found(1))
	}
	n.m.Stop()
	n.startManager() // loaded from the database
	checkContentIndex(t, n.m)
	if found(1) != first || found(2) != other {
		t.Fatalf("after a restart: %d, %d", found(1), found(2))
	}
	if err := n.m.Cancel([]int64{first, other}, false); err != nil {
		t.Fatal(err)
	}
	checkContentIndex(t, n.m)
	if len(n.m.byKey) != 0 {
		t.Fatalf("%d contents left in the index", len(n.m.byKey))
	}
}

// BenchmarkHaveReceived: a friend's HaveUpdate with 100,000 downloads in
// the list.
func BenchmarkHaveReceived(b *testing.B) {
	m := NewManager(context.Background(), ManagerOptions{Log: testLog()})
	const downloads = 100_000
	var k ContentKey
	for i := range downloads {
		var root [index.HashSize]byte
		root[0], root[1], root[2] = byte(i), byte(i>>8), byte(i>>16)
		m.mu.Lock()
		m.addJobLocked(newJob(store.Download{ID: int64(i + 1), RootHash: root[:], Size: 1 << 20,
			State: StateQueued, Position: int64(i + 1)}))
		m.mu.Unlock()
		if i == downloads/2 {
			copy(k.Hash[:], root[:])
			k.Size = 1 << 20
		}
	}
	p := identity.PeerID{1}
	for b.Loop() {
		m.haveReceived(p, k, func(old *peerHave, n int64) *peerHave { return &peerHave{bits: newBitfield(n)} })
	}
}

// TestBulkChangesInOneTransaction: pausing, resuming and switching many
// downloads to in-order saves them together. A transaction for each took
// over 10 seconds for a big folder on a slow disk.
func TestBulkChangesInOneTransaction(t *testing.T) {
	n := newNode(t)
	const count = 300
	reqs := make([]Request, count)
	for i := range reqs {
		root := make([]byte, index.HashSize)
		binary.BigEndian.PutUint32(root, uint32(i+1))
		// From a friend who isn't online: they stay queued.
		reqs[i] = Request{RootHash: root, Size: 1, Name: "f", Dir: n.dir, PartDir: n.dir, Source: identity.PeerID{9}}
	}
	dls, err := n.m.Add(context.Background(), nil, reqs)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, count)
	for i, d := range dls {
		ids[i] = d.ID
	}
	path := filepath.Join(n.dir, "relvia.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, c := range []struct {
		name string
		do   func() error
		ok   func(store.Download) bool
	}{
		{"pause", func() error { return n.m.Pause(ids) },
			func(d store.Download) bool { return d.State == StatePaused }},
		{"resume", func() error { return n.m.Resume(ids) },
			func(d store.Download) bool { return d.State == StateQueued }},
		{"sequential", func() error { return n.m.SetSequential(ids, true) },
			func(d store.Download) bool { return d.Sequential }},
	} {
		// Every transaction adds at least one page to the write-ahead log.
		if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		if err := c.do(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		fi, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		if pages := fi.Size() / 4096; pages == 0 || pages >= count {
			t.Errorf("%s of %d downloads wrote %d pages", c.name, count, pages)
		}
		saved, err := n.db.Downloads(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range saved {
			if !c.ok(d) {
				t.Fatalf("%s: saved as %+v", c.name, d)
			}
		}
	}

	// An unknown one: nothing changes.
	if err := n.m.Pause([]int64{ids[0], 1 << 40}); !errors.Is(err, ErrUnknown) {
		t.Fatalf("pause unknown: %v", err)
	}
	if in, _ := n.m.Get(ids[0]); in.State != StateQueued {
		t.Fatalf("paused along with an unknown one: %+v", in)
	}
}
