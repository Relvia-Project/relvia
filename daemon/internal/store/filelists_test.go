// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

func export(t *testing.T, s *Store, shares []int64, since int64) (files, removed []string) {
	t.Helper()
	err := s.ExportList(context.Background(), shares, since, func(d ListDir) error {
		for _, f := range d.Files {
			files = append(files, fmt.Sprintf("%d:%s|%s", d.ShareID, d.Dir, f.Name))
		}
		for _, r := range d.Removed {
			removed = append(removed, fmt.Sprintf("%d:%s|%s", d.ShareID, d.Dir, r))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, removed
}

func TestExportList(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, _ := s.AddShare(ctx, Share{Path: "/a", Name: "A", AllFriends: true, CreatedAt: time.Now()})
	b, _ := s.AddShare(ctx, Share{Path: "/b", Name: "B", AllFriends: true, CreatedAt: time.Now()})
	put := func(share int64, paths ...string) int64 {
		var fs []IndexedFile
		for _, p := range paths {
			fs = append(fs, IndexedFile{ShareID: share, RelPath: p, Size: 1, MtimeNs: 3e9, RootHash: []byte{1}, ChunkHashes: []byte{1}})
		}
		rev, err := s.PutFiles(ctx, fs)
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	rev1 := put(a, "x.mkv", "d/y.mkv", "d/e/z.mkv")
	put(b, "secret.txt")

	files, removed := export(t, s, []int64{a}, 0)
	if !slices.Equal(files, []string{"1:d/e|z.mkv", "1:d|y.mkv", "1:|x.mkv"}) || removed != nil {
		t.Fatalf("snapshot %q %q", files, removed)
	}
	if files, _ := export(t, s, nil, 0); files != nil {
		t.Fatal("no shares should export nothing")
	}

	rev2 := put(a, "d/new.mkv")
	if _, err := s.RemoveFiles(ctx, a, []string{"d/e/z.mkv"}); err != nil {
		t.Fatal(err)
	}
	files, removed = export(t, s, []int64{a}, rev1)
	if !slices.Equal(files, []string{"1:d|new.mkv"}) || !slices.Equal(removed, []string{"1:d/e|z.mkv"}) {
		t.Fatalf("delta %q %q", files, removed)
	}
	if files, removed = export(t, s, []int64{a, b}, rev2); files != nil || !slices.Equal(removed, []string{"1:d/e|z.mkv"}) {
		t.Fatalf("delta 2 %q %q", files, removed)
	}

	// Pages: more files than one query reads.
	var many []string
	for i := range exportPage + 10 {
		many = append(many, fmt.Sprintf("bulk/%05d.txt", i))
	}
	put(b, many...)
	files, _ = export(t, s, []int64{b}, 0)
	if len(files) != exportPage+11 {
		t.Fatalf("paged export: %d files", len(files))
	}

	// Pruning removal records raises the floor.
	if err := s.PruneTombstones(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.TombstoneFloor(ctx); f != 0 {
		t.Fatalf("floor %d with few tombstones", f)
	}
	if _, err := s.RemoveFiles(ctx, b, many[:20]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveFiles(ctx, b, many[20:25]); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneTombstones(ctx, 5); err != nil {
		t.Fatal(err)
	}
	floor, _ := s.TombstoneFloor(ctx)
	cur, _ := s.Revision(ctx)
	if floor == 0 || floor >= cur {
		t.Fatalf("floor %d, revision %d", floor, cur)
	}
	if _, removed = export(t, s, []int64{b}, floor); len(removed) != 5 {
		t.Fatalf("kept tombstones: %d", len(removed))
	}
}

func TestRemoteLists(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := identity.PeerID{9}
	if l, err := s.RemoteList(ctx, p); err != nil || l.View != nil || l.Revision != 0 {
		t.Fatalf("empty list %+v %v", l, err)
	}
	f := func(share int64, dir, name string) RemoteChange {
		return RemoteChange{RemoteFile: RemoteFile{ShareID: share, Dir: dir, Name: name, Size: 5, Mtime: 7, RootHash: []byte{1, 2}}}
	}
	if err := s.ApplyRemoteChanges(ctx, p, []RemoteChange{f(1, "", "a"), f(1, "d", "b"), f(2, "", "c")}); err != nil {
		t.Fatal(err)
	}
	upd := f(1, "d", "b")
	upd.Size = 99
	gone := f(1, "", "a")
	gone.Removed = true
	if err := s.ApplyRemoteChanges(ctx, p, []RemoteChange{upd, gone}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	// Share 2 is no longer listed: its files go.
	if err := s.FinishRemoteList(ctx, RemoteList{Peer: p, View: []byte{7}, Revision: 12, SyncedAt: now},
		[]RemoteShare{{ID: 1, Name: "Films"}}); err != nil {
		t.Fatal(err)
	}
	var got []RemoteFile
	s.RemoteFiles(ctx, p, func(f RemoteFile) error { got = append(got, f); return nil })
	if len(got) != 1 || got[0].Name != "b" || got[0].Size != 99 || got[0].Dir != "d" {
		t.Fatalf("files %+v", got)
	}
	l, _ := s.RemoteList(ctx, p)
	if string(l.View) != "\x07" || l.Revision != 12 || !l.SyncedAt.Equal(now) {
		t.Fatalf("list %+v", l)
	}
	if sh, _ := s.RemoteShares(ctx, p); len(sh) != 1 || sh[0].Name != "Films" {
		t.Fatalf("shares %+v", sh)
	}
	if all, _ := s.RemoteLists(ctx); len(all) != 1 || all[0].Peer != p {
		t.Fatalf("lists %+v", all)
	}
	if err := s.ClearRemoteList(ctx, p); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.RemoteLists(ctx); len(all) != 0 {
		t.Fatal("not cleared")
	}
}

// A full snapshot is staged as a new generation: until it's finished,
// readers see the old one, and the old one's rows go afterwards.
func TestRemoteListGenerations(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := identity.PeerID{9}
	f := func(name string, hash byte) RemoteChange {
		return RemoteChange{RemoteFile: RemoteFile{ShareID: 1, Name: name, Size: 5, RootHash: []byte{hash}}}
	}
	names := func() []string {
		var out []string
		s.RemoteFiles(ctx, p, func(f RemoteFile) error { out = append(out, f.Name); return nil })
		slices.Sort(out)
		return out
	}
	holders := func(hash byte) int {
		h, err := s.RemoteHolders(ctx, []byte{hash}, 5)
		if err != nil {
			t.Fatal(err)
		}
		return len(h)
	}
	shares := []RemoteShare{{ID: 1, Name: "Share"}}
	if err := s.ApplyRemoteChanges(ctx, p, []RemoteChange{f("old", 1)}); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRemoteList(ctx, RemoteList{Peer: p, View: []byte{1}, Revision: 3}, shares); err != nil {
		t.Fatal(err)
	}

	if err := s.StageRemoteChanges(ctx, p, 1, []RemoteChange{f("new", 2)}); err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, []string{"old"}) || holders(1) != 1 || holders(2) != 0 {
		t.Fatalf("while staging: %q, holders %d %d", got, holders(1), holders(2))
	}
	// A delta meanwhile goes to the generation in use.
	if err := s.ApplyRemoteChanges(ctx, p, []RemoteChange{f("delta", 3)}); err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, []string{"delta", "old"}) {
		t.Fatalf("after delta: %q", got)
	}

	if err := s.FinishRemoteList(ctx, RemoteList{Peer: p, View: []byte{2}, Revision: 9, Gen: 1}, shares); err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, []string{"new"}) || holders(1) != 0 || holders(2) != 1 {
		t.Fatalf("after the switch: %q, holders %d %d", got, holders(1), holders(2))
	}
	if l, _ := s.RemoteList(ctx, p); l.Gen != 1 {
		t.Fatalf("gen %d", l.Gen)
	}

	// Old rows go in batches; more than one batch here.
	var many []RemoteChange
	for i := range dropGensBatch + 5 {
		many = append(many, f(fmt.Sprint("leftover", i), 4))
	}
	if err := s.StageRemoteChanges(ctx, p, 7, many); err != nil {
		t.Fatal(err)
	}
	if err := s.StageRemoteChanges(ctx, p, 0, []RemoteChange{f("older", 5)}); err != nil {
		t.Fatal(err)
	}
	if err := s.DropRemoteGens(ctx, p, 1); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM remote_files`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d rows left, %v", rows, err)
	}
}

// The network size counts each content once, whoever has it and under
// whatever name, and only the lists in use.
func TestNetworkSize(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	check := func(what string, files, bytes int64) {
		t.Helper()
		if f, b, err := s.NetworkSize(ctx); err != nil || f != files || b != bytes {
			t.Fatalf("%s: %d files, %d bytes, %v; want %d, %d", what, f, b, err, files, bytes)
		}
	}
	check("empty", 0, 0)

	share, err := s.AddShare(ctx, Share{Path: "/a", Name: "A", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutFiles(ctx, []IndexedFile{
		{ShareID: share, RelPath: "own", Size: 1, RootHash: []byte{1}, ChunkHashes: []byte{1}},
		{ShareID: share, RelPath: "copy of own", Size: 1, RootHash: []byte{1}, ChunkHashes: []byte{1}},
		{ShareID: share, RelPath: "everyone's", Size: 10, RootHash: []byte{2}, ChunkHashes: []byte{1}},
	}); err != nil {
		t.Fatal(err)
	}
	check("own files", 2, 11)

	f := func(name string, hash byte, size int64) RemoteChange {
		return RemoteChange{RemoteFile: RemoteFile{ShareID: 1, Name: name, Size: size, RootHash: []byte{hash}}}
	}
	shares := []RemoteShare{{ID: 1, Name: "Share"}}
	a, b := identity.PeerID{1}, identity.PeerID{2}
	for p, own := range map[identity.PeerID]RemoteChange{a: f("a", 3, 100), b: f("b", 4, 1000)} {
		if err := s.ApplyRemoteChanges(ctx, p, []RemoteChange{own, f("theirs", 2, 10), f("friends'", 5, 10000)}); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRemoteList(ctx, RemoteList{Peer: p, View: []byte{1}, Revision: 1}, shares); err != nil {
			t.Fatal(err)
		}
	}
	check("with friends", 5, 11111)

	// A snapshot counts once it's complete, in place of the old list.
	if err := s.StageRemoteChanges(ctx, a, 1, []RemoteChange{f("new", 6, 100000)}); err != nil {
		t.Fatal(err)
	}
	check("while staging", 5, 11111)
	if err := s.FinishRemoteList(ctx, RemoteList{Peer: a, View: []byte{2}, Revision: 2, Gen: 1}, shares); err != nil {
		t.Fatal(err)
	}
	check("after the switch", 5, 111011)
	if err := s.ClearRemoteList(ctx, b); err != nil {
		t.Fatal(err)
	}
	check("without b", 3, 100011)
}

// Migration 11 keeps the lists stored before it.
func TestRemoteFilesMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relvia.db")
	ctx := context.Background()
	all := migrations
	migrations = all[:10]
	s, err := Open(ctx, path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	p := identity.PeerID{3}
	for _, q := range []string{
		`INSERT INTO remote_lists (peer_id, view, revision, synced_at) VALUES (?, x'01', 5, 0)`,
		`INSERT INTO remote_files (peer_id, share_id, dir, name, size, mtime, root_hash) VALUES (?, 1, 'd', 'f', 5, 0, x'aa')`,
	} {
		if _, err := s.db.ExecContext(ctx, q, p[:]); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []RemoteFile
	s.RemoteFiles(ctx, p, func(f RemoteFile) error { got = append(got, f); return nil })
	if len(got) != 1 || got[0].Dir != "d" || got[0].Name != "f" {
		t.Fatalf("files %+v", got)
	}
	if h, err := s.RemoteHolders(ctx, []byte{0xaa}, 5); err != nil || len(h) != 1 {
		t.Fatalf("holders %v, %v", h, err)
	}
}

// A list's revision moves only with changes to its own shares.
func TestSharesRevision(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, _ := s.AddShare(ctx, Share{Path: "/a", Name: "A", AllFriends: true, CreatedAt: time.Now()})
	b, _ := s.AddShare(ctx, Share{Path: "/b", Name: "B", AllFriends: true, CreatedAt: time.Now()})
	rev := func(shares ...int64) int64 {
		t.Helper()
		r, err := s.SharesRevision(ctx, shares)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	put := func(share int64, p string) int64 {
		r, err := s.PutFiles(ctx, []IndexedFile{{ShareID: share, RelPath: p, Size: 1, RootHash: []byte{1}, ChunkHashes: []byte{1}}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if rev(a) != 0 || rev() != 0 {
		t.Fatal("empty shares have a revision")
	}
	ra := put(a, "x")
	rb := put(b, "y")
	if rev(a) != ra || rev(b) != rb || rev(a, b) != rb {
		t.Fatalf("revisions %d %d %d; want %d %d", rev(a), rev(b), rev(a, b), ra, rb)
	}
	removed, err := s.RemoveFiles(ctx, a, []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	if rev(a) != removed || rev(b) != rb {
		t.Fatalf("after a removal in A: %d %d", rev(a), rev(b))
	}
}
