// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// What counts as new in a friend's list, and since when.
func TestNewFiles(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := identity.PeerID{9}
	clock := int64(1000)
	s.now = func() time.Time { return time.Unix(clock, 0) }
	f := func(share int64, dir, name string, hash byte, size int64) RemoteChange {
		return RemoteChange{RemoteFile: RemoteFile{ShareID: share, Dir: dir, Name: name, Size: size, RootHash: []byte{hash}}}
	}
	gone := func(c RemoteChange) RemoteChange { c.Removed = true; return c }
	shares := []RemoteShare{{ID: 1, Name: "Share"}, {ID: 2, Name: "Other"}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	finish := func(gen int64) {
		t.Helper()
		must(s.FinishRemoteList(ctx, RemoteList{Peer: p, View: []byte{1}, Revision: 1, Gen: gen}, shares))
	}
	check := func(what string, want map[string]int64) {
		t.Helper()
		got := map[string]int64{}
		must(s.NewFiles(ctx, func(f NewFile) (bool, error) {
			if f.Peer != p {
				t.Fatalf("peer %v", f.Peer)
			}
			got[fmt.Sprintf("%d:%s/%s", f.ShareID, f.Dir, f.Name)] = f.Seen
			return true, nil
		}))
		if !maps.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}

	// Their first list: nothing is new.
	first := []RemoteChange{f(1, "", "old", 1, 5), f(1, "", "empty", 9, 0)}
	must(s.StageRemoteChanges(ctx, p, 1, first))
	finish(1)
	check("first list", nil)

	// Added; changed in place; renamed (the delta lists the new name before
	// the old one's removal); another empty file.
	clock = 2000
	must(s.ApplyRemoteChanges(ctx, p, []RemoteChange{f(1, "a", "new", 2, 5), f(1, "", "old", 3, 6), f(1, "", "empty2", 9, 0)}))
	check("added", map[string]int64{"1:a/new": 2000, "1:/empty2": 2000})
	clock = 3000
	must(s.ApplyRemoteChanges(ctx, p, []RemoteChange{f(1, "b", "new2", 2, 5), f(1, "b", "old2", 3, 6),
		gone(f(1, "a", "new", 2, 5)), gone(f(1, "", "old", 3, 6))}))
	check("moved", map[string]int64{"1:b/new2": 2000, "1:/empty2": 2000})
	must(s.ApplyRemoteChanges(ctx, p, []RemoteChange{f(1, "b", "new2", 4, 7)}))
	check("changed", map[string]int64{"1:b/new2": 2000, "1:/empty2": 2000})

	// A full snapshot keeps the times, also of a file moved meanwhile, and
	// doesn't show before it's complete.
	clock = 4000
	must(s.StageRemoteChanges(ctx, p, 2, []RemoteChange{f(2, "c", "moved", 4, 7), f(1, "b", "old2", 3, 6),
		f(1, "", "empty", 9, 0), f(1, "", "empty2", 9, 0), f(2, "c", "newer", 5, 5)}))
	check("staged", map[string]int64{"1:b/new2": 2000, "1:/empty2": 2000})
	finish(2)
	must(s.DropRemoteGens(ctx, p, 2))
	want := map[string]int64{"2:c/moved": 2000, "1:/empty2": 2000, "2:c/newer": 4000}
	check("snapshot", want)

	// By folder and time.
	in := func(share int64, dir string, below bool, from, to int64) (n int) {
		t.Helper()
		must(s.NewFilesIn(ctx, p, share, dir, below, from, to, func(NewFile) (bool, error) { n++; return true, nil }))
		return n
	}
	if a, b, c, d := in(2, "c", false, 1, 9999), in(2, "", true, 3000, 9999), in(2, "", false, 1, 9999),
		in(1, "", true, 0, 9999); a != 2 || b != 1 || c != 0 || d != 1 {
		t.Fatalf("in folders: %d %d %d %d", a, b, c, d)
	}

	// Someone else's copy of the same content doesn't matter; starting over
	// does.
	must(s.ClearRemoteList(ctx, p))
	must(s.StageRemoteChanges(ctx, p, 1, []RemoteChange{f(1, "", "again", 5, 5)}))
	finish(1)
	check("added again", nil)
}

// Empty files all have the same content: thousands of them mustn't make
// each other slow to add.
func TestNewFilesManyEmpty(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := identity.PeerID{9}
	if err := s.FinishRemoteList(ctx, RemoteList{Peer: p, View: []byte{1}}, []RemoteShare{{ID: 1}}); err != nil {
		t.Fatal(err)
	}
	var many []RemoteChange
	for i := range 20_000 {
		many = append(many, RemoteChange{RemoteFile: RemoteFile{ShareID: 1, Name: fmt.Sprint(i), RootHash: []byte{9}}})
	}
	start := time.Now()
	if err := s.StageRemoteChanges(ctx, p, 1, many); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("took %v", d)
	}
}
