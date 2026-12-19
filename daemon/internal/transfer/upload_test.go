// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"math"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/index"
	"git.drakia.xyz/Relvia/slop/daemon/internal/store"
	"git.drakia.xyz/Relvia/slop/daemon/proto"
)

// rawChunkRequest sends a ChunkRequest with the given wire values to src
// and returns the reply's status.
func (n *node) rawChunkRequest(src *node, root []byte, size, i uint64) pb.TransferStatus {
	n.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, reply, err := request(ctx, n.pm, src.id.ID, &pb.Envelope{Msg: &pb.Envelope_ChunkRequest{
		ChunkRequest: &pb.ChunkRequest{RootHash: root, Size: size, Index: i}}})
	if err != nil {
		n.t.Fatalf("chunk request (size %d, index %d): %v", size, i, err)
	}
	defer finish(st)
	r := reply.GetChunkReply()
	if r == nil {
		n.t.Fatalf("unexpected reply %v", reply)
	}
	return r.Status
}

// TestChunkRequestOutOfRange: an index or size of 2^63 or more (negative
// as an int64) is refused, not served or a crash, for content we're still
// downloading and for an indexed file.
func TestChunkRequestOutOfRange(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, bob, carol)
	const n = 8
	data := randomData(n * index.ChunkSize)
	f := alice.addFile("big.bin", data)
	full := bob.addFile("full.bin", randomData(3*index.ChunkSize))

	// Bob holds half of f: a partial source.
	gate := make(chan struct{})
	alice.gate.Store(&gate)
	defer close(gate)
	idB := bob.download(alice, f, "big.bin")
	for range n / 2 {
		gate <- struct{}{}
	}
	eventually(t, "half at Bob", func() bool { return bob.info(idB).ChunksDone == n/2 })

	bad := []uint64{math.MaxUint64, 1<<63 + 5, 1 << 63}
	for _, src := range []store.IndexedFile{f, full} {
		for _, i := range bad {
			if got := carol.rawChunkRequest(bob, src.RootHash, uint64(src.Size), i); got != pb.TransferStatus_TRANSFER_NOT_FOUND {
				t.Errorf("%x index %d: status %v", src.RootHash[:4], i, got)
			}
		}
		// A size that turns negative as an int64.
		if got := carol.rawChunkRequest(bob, src.RootHash, math.MaxUint64, 0); got != pb.TransferStatus_TRANSFER_NOT_FOUND {
			t.Errorf("%x huge size: status %v", src.RootHash[:4], got)
		}
	}
	if got := bob.stale.Load(); got != 0 {
		t.Errorf("%d rescans queued", got)
	}
	// Bob is still up and serving.
	if got := carol.rawChunkRequest(bob, full.RootHash, uint64(full.Size), 0); got != pb.TransferStatus_TRANSFER_OK {
		t.Fatalf("valid request: status %v", got)
	}
}

func TestBitfieldOutOfRange(t *testing.T) {
	b := newBitfield(16)
	for _, i := range []int64{-1, -9, math.MinInt64, 16, 1 << 40, math.MaxInt64} {
		b.set(i)
		b.clear(i)
		if b.has(i) {
			t.Errorf("has(%d)", i)
		}
	}
	if b.count() != 0 {
		t.Fatalf("count %d", b.count())
	}
	b.set(15)
	if !b.has(15) || b.count() != 1 {
		t.Fatal("in-range set lost")
	}
}
