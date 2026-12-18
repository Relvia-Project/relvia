// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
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
