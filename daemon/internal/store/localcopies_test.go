// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

func TestLocalCopies(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, _ := s.AddShare(ctx, Share{Path: "/a", Name: "Films", AllFriends: true, CreatedAt: time.Now()})
	b, _ := s.AddShare(ctx, Share{Path: "/b", Name: "Hidden", CreatedAt: time.Now()}) // shared with nobody
	hash := func(n byte) []byte {
		h := make([]byte, 32)
		h[0] = n
		return h
	}
	key := func(n byte, size int64) ContentKey {
		var k ContentKey
		copy(k.Hash[:], hash(n))
		k.Size = size
		return k
	}
	files := []IndexedFile{
		{ShareID: a, RelPath: "Marvel/b.mkv", Size: 10, RootHash: hash(1)},
		{ShareID: a, RelPath: "Marvel/a.mkv", Size: 10, RootHash: hash(1)}, // second copy
		{ShareID: b, RelPath: "x.bin", Size: 20, RootHash: hash(2)},
		{ShareID: a, RelPath: "y.bin", Size: 30, RootHash: hash(3)},
	}
	for i := range files {
		files[i].MtimeNs = 1e9
		files[i].ChunkHashes = []byte{1}
	}
	if _, err := s.PutFiles(ctx, files); err != nil {
		t.Fatal(err)
	}

	// Enough keys to need several batches.
	keys := []ContentKey{key(1, 10), key(2, 20), key(3, 31), key(9, 10)}
	for i := 0; i < 2*localCopiesBatch; i++ {
		keys = append(keys, key(200, int64(i)))
	}
	keys = append(keys, key(3, 30))
	got, err := s.LocalCopies(ctx, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d copies: %+v", len(got), got)
	}
	if c := got[key(1, 10)]; c != (LocalCopy{ShareID: a, ShareName: "Films", RelPath: "Marvel/a.mkv"}) {
		t.Fatalf("first copy by path: %+v", c)
	}
	if c := got[key(2, 20)]; c.ShareName != "Hidden" {
		t.Fatalf("shares visible to nobody count too: %+v", c)
	}
	if _, ok := got[key(3, 31)]; ok {
		t.Fatal("a different size is different content")
	}
	if c, ok := got[key(3, 30)]; !ok || c.RelPath != "y.bin" {
		t.Fatalf("key in the last batch: %+v", c)
	}
	if got, err := s.LocalCopies(ctx, nil); err != nil || len(got) != 0 {
		t.Fatal("no keys", got, err)
	}
}
