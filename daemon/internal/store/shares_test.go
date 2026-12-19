// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

func TestShares(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	friend := identity.PeerID{1, 2, 3}

	id, err := s.AddShare(ctx, Share{Path: "/data/films", Name: "Films", AllFriends: true, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddShare(ctx, Share{Path: "/data/films", Name: "x"}); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate share: %v", err)
	}
	if err := s.UpdateShare(ctx, Share{ID: id, Name: "Movies", Friends: []identity.PeerID{friend}}); err != nil {
		t.Fatal(err)
	}
	sh, err := s.Share(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if sh.Name != "Movies" || sh.AllFriends || len(sh.Friends) != 1 || sh.Friends[0] != friend {
		t.Fatalf("share after update: %+v", sh)
	}

	rev1, err := s.PutFiles(ctx, []IndexedFile{
		{ShareID: id, RelPath: "a.mkv", Size: 10, MtimeNs: 5, RootHash: []byte{1}, ChunkHashes: []byte{2}},
		{ShareID: id, RelPath: "sub/b.mkv", Size: 20, MtimeNs: 6, RootHash: []byte{3}, ChunkHashes: []byte{4}},
	})
	if err != nil {
		t.Fatal(err)
	}
	stats, err := s.ShareFileStats(ctx, id)
	if err != nil || len(stats) != 2 || stats["sub/b.mkv"].Size != 20 {
		t.Fatalf("stats: %v %v", stats, err)
	}
	rev2, err := s.RemoveFiles(ctx, id, []string{"a.mkv"})
	if err != nil || rev2 <= rev1 {
		t.Fatalf("remove: rev %d after %d, %v", rev2, rev1, err)
	}
	if _, err := s.File(ctx, id, "a.mkv"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed file still there: %v", err)
	}
	tot, err := s.ShareTotals(ctx)
	if err != nil || tot[id] != (ShareTotals{Files: 1, Bytes: 20}) {
		t.Fatalf("totals: %v %v", tot, err)
	}
	if cur, _ := s.Revision(ctx); cur != rev2 {
		t.Fatalf("revision %d, want %d", cur, rev2)
	}

	if err := s.DeleteShare(ctx, id); err != nil {
		t.Fatal(err)
	}
	if stats, _ := s.ShareFileStats(ctx, id); len(stats) != 0 {
		t.Fatalf("files survive share deletion: %v", stats)
	}
}

// TestParentDirSQL checks that migration 4's SQL expression agrees with
// ParentDir.
func TestParentDirSQL(t *testing.T) {
	s, _ := open(t)
	for _, p := range []string{"a.txt", "d/a.txt", "d/e/f.mkv", "x y/z.w/q", "ü/ö.txt"} {
		var got string
		err := s.db.QueryRowContext(context.Background(),
			`SELECT rtrim(rtrim(?1, replace(?1, '/', '')), '/')`, p).Scan(&got)
		if err != nil {
			t.Fatal(err)
		}
		if got != ParentDir(p) {
			t.Errorf("%q: SQL gives %q, ParentDir %q", p, got, ParentDir(p))
		}
	}
}

func TestDirQueries(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	id, _ := s.AddShare(ctx, Share{Path: "/s", Name: "s", AllFriends: true, CreatedAt: time.Now()})
	var files []IndexedFile
	for _, p := range []string{"r.txt", "a/1", "a/2", "a/b/3", "a0/4", "ab/5"} {
		files = append(files, IndexedFile{ShareID: id, RelPath: p, RootHash: []byte{1}, ChunkHashes: []byte{}})
	}
	if _, err := s.PutFiles(ctx, files); err != nil {
		t.Fatal(err)
	}
	st, err := s.DirFileStats(ctx, id, "a")
	if err != nil || len(st) != 2 {
		t.Fatalf("DirFileStats(a): %v %v", st, err)
	}
	dirs, err := s.IndexedDirs(ctx, id, "a")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(dirs)
	if !slices.Equal(dirs, []string{"a", "a/b"}) {
		t.Fatalf("IndexedDirs(a) = %v (must not include a0 or ab)", dirs)
	}
	if all, _ := s.IndexedDirs(ctx, id, ""); len(all) != 5 {
		t.Fatalf("IndexedDirs(\"\") = %v", all)
	}
	if _, err := s.RemoveDirs(ctx, id, []string{"a/b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.File(ctx, id, "a/b/3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("file in removed dir: %v", err)
	}
	if _, err := s.File(ctx, id, "a/1"); err != nil {
		t.Fatalf("file outside removed dir: %v", err)
	}
}
