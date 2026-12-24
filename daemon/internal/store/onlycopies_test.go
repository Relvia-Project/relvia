// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// Which files have one copy only, ours and friends'.
func TestOnlyCopies(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, b := identity.PeerID{1}, identity.PeerID{2}
	total := func(m map[int64][]DirTotals) []string {
		var out []string
		for id, dirs := range m {
			for _, d := range dirs {
				out = append(out, fmt.Sprintf("%d:%s %d/%d", id, d.Dir, d.Files, d.Bytes))
			}
		}
		slices.Sort(out)
		return out
	}
	check := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
	}
	own := func(what string, want ...string) {
		t.Helper()
		m, err := s.OwnOnlyDirs(ctx)
		must(err)
		check(what, total(m), want...)
	}
	theirs := func(what string, p identity.PeerID, want ...string) {
		t.Helper()
		m, err := s.RemoteOnlyDirs(ctx, p)
		must(err)
		check(what, total(m), want...)
	}

	var ids []int64
	for _, n := range []string{"a", "hidden"} {
		id, err := s.AddShare(ctx, Share{Path: "/" + n, Name: n, AllFriends: n == "a", CreatedAt: time.Now()})
		must(err)
		ids = append(ids, id)
	}
	put := func(share int64, rel string, hash byte, size int64) IndexedFile {
		return IndexedFile{ShareID: share, RelPath: rel, Size: size, RootHash: []byte{hash}, ChunkHashes: []byte{1}}
	}
	_, err := s.PutFiles(ctx, []IndexedFile{
		put(ids[0], "x/mine", 1, 1), put(ids[0], "x/mine again", 1, 1), // two copies here are one place
		put(ids[0], "x/shared", 2, 10), put(ids[0], "empty", 9, 0),
		put(ids[1], "private", 3, 100), // nobody can see it: still ours
	})
	must(err)
	own("no friends", "1:x 3/12", "2: 1/100")

	f := func(dir, name string, hash byte, size int64) RemoteChange {
		return RemoteChange{RemoteFile: RemoteFile{ShareID: 1, Dir: dir, Name: name, Size: size, RootHash: []byte{hash}}}
	}
	shares := []RemoteShare{{ID: 1, Name: "Share"}}
	must(s.ApplyRemoteChanges(ctx, a, []RemoteChange{f("", "shared", 2, 10), f("d/e", "alice's", 4, 7),
		f("d/e", "alice's again", 4, 7), f("d", "both", 5, 3), f("d", "ours too", 3, 100), f("", "empty", 9, 0),
		f("d0", "beside", 7, 2)}))
	must(s.FinishRemoteList(ctx, RemoteList{Peer: a, View: []byte{1}, Revision: 1}, shares))
	must(s.ApplyRemoteChanges(ctx, b, []RemoteChange{f("", "both", 5, 3), f("", "bob's", 6, 9)}))
	must(s.FinishRemoteList(ctx, RemoteList{Peer: b, View: []byte{1}, Revision: 1}, shares))
	own("with friends", "1:x 2/2")
	theirs("alice", a, "1:d/e 2/14", "1:d0 1/2")
	theirs("bob", b, "1: 1/9")

	// The same content counts once in the total.
	if n, size, err := s.OwnOnlyTotals(ctx); err != nil || n != 1 || size != 1 {
		t.Fatalf("totals %d, %d, %v", n, size, err)
	}
	list, err := s.OwnOnlyFiles(ctx, ids[0], "x")
	must(err)
	if len(list) != 2 || list[0].Size != 1 {
		t.Fatalf("own files %+v", list)
	}
	names := func(dir string, below bool, limit int) (out []string) {
		t.Helper()
		files, err := s.RemoteOnlyFiles(ctx, a, 1, dir, below, limit)
		must(err)
		for _, f := range files {
			out = append(out, f.Dir+"/"+f.Name)
		}
		slices.Sort(out)
		return out
	}
	check("in d", names("d", false, -1))
	check("in d/e", names("d/e", false, -1), "d/e/alice's", "d/e/alice's again")
	check("below d", names("d", true, -1), "d/e/alice's", "d/e/alice's again")
	check("below the root", names("", true, -1), "d/e/alice's", "d/e/alice's again", "d0/beside")
	if n := names("", true, 2); len(n) != 2 {
		t.Fatalf("limited to 2: %q", n)
	}

	// A list counts once it has arrived in full.
	must(s.StageRemoteChanges(ctx, b, 1, []RemoteChange{f("", "mine", 1, 1), f("", "alice's", 4, 7)}))
	own("while staging", "1:x 2/2")
	theirs("alice while staging", a, "1:d/e 2/14", "1:d0 1/2")
	theirs("bob while staging", b, "1: 1/9")
	must(s.FinishRemoteList(ctx, RemoteList{Peer: b, View: []byte{2}, Revision: 2, Gen: 1}, shares))
	own("after the switch")
	theirs("alice after the switch", a, "1:d 1/3", "1:d0 1/2")
	must(s.ClearRemoteList(ctx, b))
	own("without bob", "1:x 2/2")
	theirs("alice without bob", a, "1:d 1/3", "1:d/e 2/14", "1:d0 1/2")
}
