// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

func onlyService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "relvia.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); db.Close() })
	s := New(ctx, Options{Store: db, Shares: func() []store.Share {
		l, err := db.Shares(ctx)
		if err != nil {
			t.Error(err)
		}
		return l
	}})
	return s, db
}

func setRemote(t *testing.T, s *Service, p identity.PeerID, changes ...store.RemoteChange) {
	t.Helper()
	if err := s.opts.Store.ApplyRemoteChanges(context.Background(), p, changes); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.listLocked(p)
	l.share(1).name = "Share"
	s.applyLocked(l, changes)
	l.rev++
}

func content(dir, name string, hash byte, size int64) store.RemoteChange {
	h := make([]byte, 32)
	h[0] = hash
	return store.RemoteChange{RemoteFile: store.RemoteFile{ShareID: 1, Dir: dir, Name: name, Size: size, RootHash: h}}
}

// The folders and files with only one copy, with totals that agree.
func TestBrowseOnlyCopies(t *testing.T) {
	ctx := context.Background()
	s, db := onlyService(t)
	alice, bob := identity.PeerID{1}, identity.PeerID{2}
	id, err := db.AddShare(ctx, store.Share{Path: "/a", Name: "Mine", AllFriends: true, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.AddShare(ctx, store.Share{Path: "/b", Name: "Copied", AllFriends: true, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	put := func(share int64, rel string, hash byte, size int64) {
		t.Helper()
		if _, err := db.PutFiles(ctx, []store.IndexedFile{{ShareID: share, RelPath: rel, Size: size,
			RootHash: content("", "", hash, 0).RootHash, ChunkHashes: []byte{1}}}); err != nil {
			t.Fatal(err)
		}
	}
	put(id, "b.txt", 1, 1)
	put(id, "A.txt", 2, 2)
	put(id, "both/here", 10, 50)
	put(id, "deep/er/one", 3, 4)
	put(id, "deep/two", 4, 8)
	put(id, "f\xfcr/x\xfc", 5, 16)
	put(other, "copied", 10, 50)
	setRemote(t, s, alice, content("", "copy", 10, 50), content("Only/Sub", "z", 20, 5), content("Only", "Y", 21, 6),
		content("Only", "x", 22, 7), content("Common", "c", 23, 8), content("Only/Sub", "c", 23, 8))
	setRemote(t, s, bob, content("", "c", 23, 8))

	// walk sums up what's listed, page by page, and compares it with the
	// totals of the folders on the way.
	type lister func(share int64, path string, offset, limit int) (Listing, error)
	var walk func(list lister, share int64, path string) (files, bytes int64, names []string)
	walk = func(list lister, share int64, path string) (files, bytes int64, names []string) {
		t.Helper()
		for offset := 0; ; offset++ {
			l, err := list(share, path, offset, 1)
			if err != nil {
				t.Fatalf("%d %q: %v", share, path, err)
			}
			if len(l.Folders)+len(l.Files) == 0 {
				if offset != l.Total {
					t.Fatalf("%q: %d entries, total %d", path, offset, l.Total)
				}
				return files, bytes, names
			}
			for _, f := range l.Files {
				files++
				bytes += f.Size
				names = append(names, path+"/"+f.Name)
			}
			for _, f := range l.Folders {
				sub := f.Name
				if share == 0 {
					sub = ""
				} else if path != "" {
					sub = path + "/" + f.Name
				}
				n, b, in := walk(list, f.ShareID, sub)
				if n != f.Files || b != f.Bytes || n == 0 {
					t.Fatalf("%q has %d files, %d bytes; listed as %+v", sub, n, b, f)
				}
				files, bytes, names = files+n, bytes+b, append(names, in...)
			}
		}
	}
	own := func(share int64, path string, offset, limit int) (Listing, error) {
		return s.BrowseOwn(ctx, nil, share, path, true, offset, limit)
	}
	hers := func(share int64, path string, offset, limit int) (Listing, error) {
		return s.BrowseOnly(ctx, alice, share, path, offset, limit)
	}
	if _, _, names := walk(own, 0, ""); !slices.Equal(names,
		[]string{"deep/er/one", "deep/two", "f%FCr/x%FC", "/A.txt", "/b.txt"}) {
		t.Fatalf("ours %q", names)
	}
	if _, _, names := walk(hers, 0, ""); !slices.Equal(names, []string{"Only/Sub/z", "Only/x", "Only/Y"}) {
		t.Fatalf("Alice's %q", names)
	}
	top, err := own(0, "", 0, 10)
	if err != nil || len(top.Folders) != 1 || top.Folders[0].Name != "Mine" || !top.Folders[0].HasFolders {
		t.Fatalf("top %+v, %v", top, err)
	}
	// A folder without any is empty; one that doesn't exist is an error.
	for path, want := range map[string]error{"both": nil, "nope": ErrNotFound} {
		if l, err := own(id, path, 0, 10); !errors.Is(err, want) || l.Total != 0 {
			t.Fatalf("own %q: %+v, %v", path, l, err)
		}
	}
	for path, want := range map[string]error{"Common": nil, "nope": ErrNotFound} {
		if l, err := hers(1, path, 0, 10); !errors.Is(err, want) || l.Total != 0 {
			t.Fatalf("Alice's %q: %+v, %v", path, l, err)
		}
	}

	tree := func(path string, limit int) (out []string, err error) {
		files, _, err := s.TreeOnly(ctx, alice, 1, path, limit)
		for _, f := range files {
			out = append(out, f.RelDir+"/"+f.Name)
		}
		return out, err
	}
	if got, err := tree("", 3); err != nil || !slices.Equal(got, []string{"Only/x", "Only/Y", "Only/Sub/z"}) {
		t.Fatalf("tree %q, %v", got, err)
	}
	if got, err := tree("Only", 3); err != nil || !slices.Equal(got, []string{"/x", "/Y", "Sub/z"}) {
		t.Fatalf("tree of Only %q, %v", got, err)
	}
	if _, err := tree("", 2); !errors.Is(err, ErrTooMany) {
		t.Fatalf("tree of 2: %v", err)
	}
}

// Results are renewed when something changed, but not all the time, and slow
// ones don't hold up a request.
func TestOnlyCopiesKept(t *testing.T) {
	ctx := context.Background()
	s, db := onlyService(t)
	alice := identity.PeerID{1}
	id, err := db.AddShare(ctx, store.Share{Path: "/a", Name: "Mine", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	calc := func() int {
		t.Helper()
		v, err := s.calculate(ctx, "test", func(context.Context) (any, error) { runs++; return runs, nil })
		if err != nil {
			t.Fatal(err)
		}
		return v.(int)
	}
	// age makes the kept result one that took a time, a while ago.
	age := func(took, ago time.Duration) {
		s.only.mu.Lock()
		defer s.only.mu.Unlock()
		r := s.only.results["test"]
		r.took, r.done = took, time.Now().Add(-ago)
	}
	calc()
	age(time.Hour, time.Hour)
	if n := calc(); n != 1 {
		t.Fatalf("calculated %d times with nothing changed", n)
	}
	put := func(name string) {
		t.Helper()
		if _, err := db.PutFiles(ctx, []store.IndexedFile{{ShareID: id, RelPath: name, Size: 1,
			RootHash: []byte{1}, ChunkHashes: []byte{1}}}); err != nil {
			t.Fatal(err)
		}
	}
	want := 1
	for what, change := range map[string]func(){
		"a file indexed":  func() { put("new") },
		"a list changed":  func() { setRemote(t, s, alice, content("", fmt.Sprint(runs), 1, 1)) },
		"a friend gone":   func() { s.mu.Lock(); delete(s.lists, alice); s.mu.Unlock() },
		"a share removed": func() { _ = db.DeleteShare(ctx, id) },
	} {
		if what == "a friend gone" {
			setRemote(t, s, alice, content("", "x", 1, 1))
			age(0, time.Hour)
			calc()
			want = runs
		}
		change()
		age(3*time.Second, 50*time.Second)
		if n := calc(); n != want {
			t.Fatalf("%s: calculated again too soon", what)
		}
		age(3*time.Second, 61*time.Second)
		if n := calc(); n != want+1 {
			t.Fatalf("%s: %d calculations, want %d", what, n, want+1)
		}
		want++
		if what == "a share removed" {
			if id, err = db.AddShare(ctx, store.Share{Path: "/a", Name: "Mine", CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			age(0, time.Hour)
			calc()
			want = runs
		}
	}

	// A slow one goes on after the request gave up, for the next.
	s.only.wait = time.Millisecond
	release := make(chan struct{})
	slow := func() (any, error) {
		return s.calculate(ctx, "slow", func(context.Context) (any, error) { <-release; return "done", nil })
	}
	for range 2 {
		if _, err := slow(); !errors.Is(err, ErrNotReady) {
			t.Fatalf("slow: %v", err)
		}
	}
	close(release)
	s.only.wait = 10 * time.Second
	if v, err := slow(); err != nil || v != "done" {
		t.Fatalf("slow: %v, %v", v, err)
	}
}
