// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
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
