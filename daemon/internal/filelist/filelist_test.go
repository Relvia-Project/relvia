// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"context"
	"math"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

func change(dir, name string, size int64) store.RemoteChange {
	h := make([]byte, 32)
	h[0] = byte(size)
	return store.RemoteChange{RemoteFile: store.RemoteFile{ShareID: 1, Dir: dir, Name: name, Size: size, RootHash: h}}
}

func removal(dir, name string) store.RemoteChange {
	c := change(dir, name, 0)
	c.Removed = true
	return c
}

func listing(t *testing.T, s *Service, p identity.PeerID, path string) (folders, files []string) {
	t.Helper()
	l, err := s.Browse(p, 1, path, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range l.Folders {
		folders = append(folders, f.Name)
	}
	for _, f := range l.Files {
		files = append(files, f.Name)
	}
	return folders, files
}

// TestApply covers the in-memory tree: totals, replacing and removing files
// (also twice in one batch), and dropping empty folders.
func TestApply(t *testing.T) {
	s := New(context.Background(), Options{})
	p := identity.PeerID{1}
	s.mu.Lock()
	l := s.listLocked(p)
	s.applyLocked(l, []store.RemoteChange{
		change("", "top.txt", 1),
		change("a/b", "deep.mkv", 10),
		change("a/b", "deep.mkv", 20), // replaced within the batch
		change("a", "gone.txt", 5),
		removal("a", "gone.txt"), // removed within the batch
		change("c", "x", 3),
	})
	s.dropSharesLocked(l, []*pb.SharedFolder{{Id: 1, Name: "Share"}})
	s.mu.Unlock()
	if l.files != 3 || l.bytes != 24 {
		t.Fatalf("totals %d files, %d bytes", l.files, l.bytes)
	}
	if s.ix.Len() != 3 {
		t.Fatalf("index has %d docs", s.ix.Len())
	}
	top, _ := s.Browse(p, 0, "", 0, 1000)
	if len(top.Folders) != 1 || top.Folders[0].Name != "Share" || top.Folders[0].Files != 3 || top.Folders[0].Bytes != 24 {
		t.Fatalf("top %+v", top)
	}
	if folders, files := listing(t, s, p, ""); !slices.Equal(folders, []string{"a", "c"}) || !slices.Equal(files, []string{"top.txt"}) {
		t.Fatalf("root %q %q", folders, files)
	}
	if folders, files := listing(t, s, p, "a"); !slices.Equal(folders, []string{"b"}) || files != nil {
		t.Fatalf("a %q %q", folders, files)
	}
	l2, _ := s.Browse(p, 1, "a/b", 0, 1000)
	if len(l2.Files) != 1 || l2.Files[0].Size != 20 {
		t.Fatalf("a/b %+v", l2)
	}

	// Update, then remove the only file of a nested folder: the empty
	// folders go, totals follow.
	s.mu.Lock()
	s.applyLocked(l, []store.RemoteChange{change("c", "x", 7), removal("a/b", "deep.mkv"), removal("nope", "x")})
	s.mu.Unlock()
	if folders, _ := listing(t, s, p, ""); !slices.Equal(folders, []string{"c"}) {
		t.Fatalf("after removal %q", folders)
	}
	if _, err := s.Browse(p, 1, "a", 0, 1000); err != ErrNotFound {
		t.Fatalf("pruned folder: %v", err)
	}
	if l.files != 2 || l.bytes != 8 || s.ix.Len() != 2 {
		t.Fatalf("totals %d/%d, index %d", l.files, l.bytes, s.ix.Len())
	}

	if err := s.ix.Commit(); err != nil {
		t.Fatal(err)
	}
	res, err := s.Search(Query{Query: search.Query{Text: "top"}})
	if err != nil || len(res.Results) != 1 || res.Results[0].Locations[0].ShareName != "Share" ||
		res.Results[0].Locations[0].Peer != p {
		t.Fatalf("search %+v %v", res, err)
	}

	// Shares are found by name too, and only with files the filters let
	// through.
	for _, c := range []struct {
		q     search.Query
		files int64 // 0: not found
	}{
		{search.Query{Text: "shar"}, 2},
		{search.Query{Text: "share", MinSize: 7}, 2},
		{search.Query{Text: "share", MinSize: 8}, 0},
		{search.Query{Text: "share", Kinds: []search.Kind{search.KindVideo}}, 0},
	} {
		res, err := s.Search(Query{Query: c.q})
		if err != nil {
			t.Fatal(err)
		}
		if c.files == 0 {
			if len(res.Folders) != 0 || res.TotalFolders != 0 {
				t.Errorf("%+v found %+v", c.q, res.Folders)
			}
			continue
		}
		if len(res.Folders) != 1 || res.TotalFolders != 1 || res.Folders[0].Name != "Share" || res.Folders[0].Path != "" ||
			res.Folders[0].Peer != p || res.Folders[0].Files != c.files || res.Folders[0].Bytes != 8 {
			t.Errorf("%+v found %+v", c.q, res.Folders)
		}
	}

	// A share the friend no longer lists goes with its files.
	s.mu.Lock()
	s.dropSharesLocked(l, nil)
	s.mu.Unlock()
	if l.files != 0 || l.bytes != 0 || s.ix.Len() != 0 {
		t.Fatalf("after dropping the share: %d/%d, index %d", l.files, l.bytes, s.ix.Len())
	}
}

func TestValidation(t *testing.T) {
	for _, n := range []string{"a.txt", "a\\b", "名前", ".hidden"} {
		if !validName(n) {
			t.Errorf("%q rejected", n)
		}
	}
	for _, n := range []string{"", ".", "..", "a/b", "a\x00", string([]byte{0xff})} {
		if validName(n) {
			t.Errorf("%q accepted", n)
		}
	}
	if !validDir("") || !validDir("a/b c/d") || validDir("a//b") || validDir("../x") || validDir("/a") {
		t.Error("validDir")
	}
	hash := make([]byte, 32)
	for _, f := range []struct {
		e  *pb.FileEntry
		ok bool
	}{
		{&pb.FileEntry{Name: "a.bin", RootHash: hash, Size: 1 << 30}, true},
		{&pb.FileEntry{Name: "a.bin", RootHash: hash, Size: index.MaxFileSize}, true},
		{&pb.FileEntry{Name: "a.bin", RootHash: hash, Size: index.MaxFileSize + 1}, false},
		{&pb.FileEntry{Name: "a.bin", RootHash: hash, Size: 1 << 63}, false},
		{&pb.FileEntry{Name: "a.bin", RootHash: hash[:31]}, false},
		{&pb.FileEntry{Name: "..", RootHash: hash}, false},
	} {
		if validFile(f.e) != f.ok {
			t.Errorf("validFile(%v) = %v", f.e, !f.ok)
		}
	}
	if got := cleanShareName(" Films/2024 "); got != "Films_2024" {
		t.Errorf("cleanShareName %q", got)
	}
	if got := cleanShareName("\x01"); got != "Shared" {
		t.Errorf("cleanShareName empty %q", got)
	}
}

// A staged snapshot is hidden from searches until swapped in, and goes
// with the list if the friend is forgotten meanwhile.
func TestStagedSnapshot(t *testing.T) {
	s := New(context.Background(), Options{})
	p := identity.PeerID{1}
	found := func() []string {
		res, err := s.Search(Query{Query: search.Query{Text: "film"}})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range res.Results {
			out = append(out, r.Locations[0].Name)
		}
		slices.Sort(out)
		return out
	}
	s.mu.Lock()
	l := s.listLocked(p)
	s.applyLocked(l, []store.RemoteChange{change("", "old film.mkv", 1)})
	st := s.stageLocked(l)
	s.applyLocked(st, []store.RemoteChange{change("", "new film.mkv", 2)})
	s.mu.Unlock()
	if got := found(); !slices.Equal(got, []string{"old film.mkv"}) {
		t.Fatalf("while staging: %q", got)
	}
	s.mu.Lock()
	s.swapLocked(l)
	s.mu.Unlock()
	if got := found(); !slices.Equal(got, []string{"new film.mkv"}) || l.files != 1 || s.ix.Len() != 1 {
		t.Fatalf("after the swap: %q, %d files, %d docs", got, l.files, s.ix.Len())
	}

	// The owners traded places: the next snapshot reuses the old one.
	s.mu.Lock()
	st = s.stageLocked(l)
	s.applyLocked(st, []store.RemoteChange{change("", "third film.mkv", 3)})
	s.mu.Unlock()
	if got := found(); !slices.Equal(got, []string{"new film.mkv"}) || len(s.ownerIDs) != 2 {
		t.Fatalf("second snapshot: %q, %d owners", got, len(s.ownerIDs))
	}
	s.mu.Lock()
	s.clearLocked(l) // Forget, minus the store
	s.mu.Unlock()
	if s.ix.Len() != 0 || l.staged != nil {
		t.Fatalf("%d docs left", s.ix.Len())
	}
}

// Tombstones are pruned periodically, not only at startup.
func TestPruneLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, Options{})
	var runs atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.pruneLoop(5*time.Millisecond, func(context.Context) error { runs.Add(1); return nil })
	}()
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if runs.Load() < 3 {
		t.Fatalf("pruned %d times", runs.Load())
	}
}

// TestBrowsePages checks paging through a folder, folders before files in
// case-insensitive order, and that the order follows each kind of change
// to the folder.
func TestBrowsePages(t *testing.T) {
	s := New(context.Background(), Options{})
	p := identity.PeerID{1}
	s.mu.Lock()
	l := s.listLocked(p)
	s.applyLocked(l, []store.RemoteChange{
		change("", "b.txt", 1), change("", "A.txt", 1), change("", "a.txt", 1), change("", "C.txt", 1),
		change("Zed", "x", 1), change("alpha", "x", 1),
	})
	s.dropSharesLocked(l, []*pb.SharedFolder{{Id: 1, Name: "Share"}})
	s.mu.Unlock()

	all := func() []string {
		t.Helper()
		var names []string
		total := -1
		for offset := 0; ; offset += 2 {
			pg, err := s.Browse(p, 1, "", offset, 2)
			if err != nil {
				t.Fatal(err)
			}
			if total >= 0 && pg.Total != total {
				t.Fatalf("total %d, then %d", total, pg.Total)
			}
			total = pg.Total
			if len(pg.Folders)+len(pg.Files) == 0 {
				if total != len(names) {
					t.Fatalf("total %d, listed %d", total, len(names))
				}
				return names
			}
			for _, f := range pg.Folders {
				names = append(names, f.Name+"/")
			}
			for _, f := range pg.Files {
				names = append(names, f.Name)
			}
		}
	}
	if got, want := all(), []string{"alpha/", "Zed/", "A.txt", "a.txt", "b.txt", "C.txt"}; !slices.Equal(got, want) {
		t.Fatalf("pages %q, want %q", got, want)
	}

	// One change at a time, each listed first, so a cached order that a
	// change fails to drop shows.
	for _, step := range []struct {
		c    store.RemoteChange
		want []string
	}{
		{removal("", "a.txt"), []string{"alpha/", "Zed/", "A.txt", "b.txt", "C.txt"}},
		{change("", "B2.txt", 1), []string{"alpha/", "Zed/", "A.txt", "b.txt", "B2.txt", "C.txt"}},
		{change("beta", "x", 1), []string{"alpha/", "beta/", "Zed/", "A.txt", "b.txt", "B2.txt", "C.txt"}},
		{removal("Zed", "x"), []string{"alpha/", "beta/", "A.txt", "b.txt", "B2.txt", "C.txt"}},
		{change("", "C.txt", 2), []string{"alpha/", "beta/", "A.txt", "b.txt", "B2.txt", "C.txt"}},
	} {
		s.mu.Lock()
		s.applyLocked(l, []store.RemoteChange{step.c})
		s.mu.Unlock()
		if got := all(); !slices.Equal(got, step.want) {
			t.Fatalf("after %s/%s: %q, want %q", step.c.Dir, step.c.Name, got, step.want)
		}
	}
	pg, _ := s.Browse(p, 1, "", 5, 10)
	if len(pg.Files) != 1 || pg.Files[0].Name != "C.txt" || pg.Files[0].Size != 2 {
		t.Fatalf("replaced file %+v", pg.Files)
	}
	if pg, _ := s.Browse(p, 0, "", 1, 10); pg.Total != 1 || len(pg.Folders) != 0 {
		t.Fatalf("past the shares %+v", pg)
	}
}

// TestVisibleOrder checks that shares are ordered by ID even where
// subtracting the IDs would overflow.
func TestVisibleOrder(t *testing.T) {
	shares := []store.Share{{ID: math.MaxInt64, AllFriends: true}, {ID: 1, AllFriends: true}, {ID: -2, AllFriends: true}}
	s := New(context.Background(), Options{Shares: func() []store.Share { return shares }})
	var got []int64
	for _, sh := range s.visible(identity.PeerID{1}) {
		got = append(got, sh.ID)
	}
	if want := []int64{-2, 1, math.MaxInt64}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}
