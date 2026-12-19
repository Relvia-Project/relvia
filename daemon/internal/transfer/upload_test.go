// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"math"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// hostile is Bob, holding half of a file he's downloading from Alice (a
// partial source) and a complete indexed file, with Carol connected to
// send him whatever she likes.
type hostile struct {
	alice, bob, carol *node
	partial, full     store.IndexedFile
	jobID             int64 // Bob's download of partial
}

const hostileChunks = 8

func newHostile(tb testing.TB) *hostile {
	tb.Helper()
	h := &hostile{alice: newNode(tb), bob: newNode(tb), carol: newNode(tb)}
	connect(tb, h.alice, h.bob)
	connect(tb, h.bob, h.carol)
	h.partial = h.alice.addFile("big.bin", randomData(hostileChunks*index.ChunkSize))
	h.full = h.bob.addFile("full.bin", randomData(3*index.ChunkSize))
	gate := make(chan struct{})
	h.alice.gate.Store(&gate)
	tb.Cleanup(func() { close(gate) })
	h.jobID = h.bob.download(h.alice, h.partial, "big.bin")
	for range hostileChunks / 2 {
		gate <- struct{}{}
	}
	eventually(tb, "half at Bob", func() bool { return h.bob.info(h.jobID).ChunksDone == hostileChunks/2 })
	return h
}

// chunkRequest sends Carol's ChunkRequest with the given wire values to
// Bob and returns the reply's status.
func (h *hostile) chunkRequest(root []byte, size, i uint64) (pb.TransferStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, reply, err := request(ctx, h.carol.pm, h.bob.id.ID, &pb.Envelope{Msg: &pb.Envelope_ChunkRequest{
		ChunkRequest: &pb.ChunkRequest{RootHash: root, Size: size, Index: i}}})
	if err != nil {
		return 0, err
	}
	defer finish(st)
	r := reply.GetChunkReply()
	if r == nil {
		return 0, ErrBadData
	}
	return r.Status, nil
}

// have is what Bob's download records Carol as having.
func (h *hostile) have() *peerHave {
	h.bob.m.mu.Lock()
	defer h.bob.m.mu.Unlock()
	if p := h.bob.m.jobs[h.jobID].avail[h.carol.id.ID]; p != nil {
		return p.clone()
	}
	return nil
}

// TestChunkRequestOutOfRange: an index or size of 2^63 or more (negative
// as an int64) is refused, not served or a crash, for content we're still
// downloading and for an indexed file.
func TestChunkRequestOutOfRange(t *testing.T) {
	h := newHostile(t)
	check := func(root []byte, size, i uint64, want pb.TransferStatus) {
		t.Helper()
		got, err := h.chunkRequest(root, size, i)
		if err != nil || got != want {
			t.Errorf("%x size %d index %d: status %v, %v; want %v", root[:4], size, i, got, err, want)
		}
	}
	for _, f := range []store.IndexedFile{h.partial, h.full} {
		for _, i := range []uint64{math.MaxUint64, 1<<63 + 5, 1 << 63} {
			check(f.RootHash, uint64(f.Size), i, pb.TransferStatus_TRANSFER_NOT_FOUND)
		}
		check(f.RootHash, math.MaxUint64, 0, pb.TransferStatus_TRANSFER_NOT_FOUND)
	}
	if got := h.bob.stale.Load(); got != 0 {
		t.Errorf("%d rescans queued", got)
	}
	// Bob is still up and serving.
	check(h.full.RootHash, uint64(h.full.Size), 0, pb.TransferStatus_TRANSFER_OK)
}

// TestHaveUpdateOutOfRange: chunk indexes of 2^63 or more (negative as an
// int64) in a HaveUpdate are ignored.
func TestHaveUpdateOutOfRange(t *testing.T) {
	h := newHostile(t)
	h.bob.m.HandleMessage(h.carol.id.ID, &pb.Envelope{Msg: &pb.Envelope_HaveUpdate{HaveUpdate: &pb.HaveUpdate{
		RootHash: h.partial.RootHash, Size: uint64(h.partial.Size),
		Chunks: []uint64{math.MaxUint64, 1 << 63, 1<<63 + 9, hostileChunks, 2},
	}}})
	got := h.have()
	if got == nil || got.complete || got.bits.count() != 1 || !got.bits.has(2) {
		t.Fatalf("Carol's chunks: %+v", got)
	}
}

// TestTooLarge: files over MaxFileSize are refused as downloads and as
// uploads.
func TestTooLarge(t *testing.T) {
	n := newNode(t)
	root := make([]byte, index.HashSize)
	_, err := n.m.Add(context.Background(), nil, []Request{{RootHash: root, Size: index.MaxFileSize + 1,
		Name: "huge.bin", Dir: n.dir, PartDir: n.dir, Source: n.id.ID}})
	if err != ErrTooLarge {
		t.Fatalf("Add: %v", err)
	}
	if _, status := n.up.lookup(n.id.ID, root, index.MaxFileSize+1); status != pb.TransferStatus_TRANSFER_NOT_FOUND {
		t.Fatalf("lookup: %v", status)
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

// pickRoot lets fuzz inputs aim at Bob's content: a root hash of 0 or 1
// bytes stands for the partial or the full file, and a size of 0 for that
// file's size. Anything else goes through as is.
func (h *hostile) pickRoot(root []byte, size uint64) ([]byte, uint64) {
	var f *store.IndexedFile
	switch len(root) {
	case 0:
		f = &h.partial
	case 1:
		f = &h.full
	default:
		return root, size
	}
	if size == 0 {
		size = uint64(f.Size)
	}
	return f.RootHash, size
}

// FuzzHandleMessage feeds a friend's availability messages, aimed at a
// running download, to Manager.HandleMessage: it must never panic, and
// must never record chunks past the end of the file.
func FuzzHandleMessage(f *testing.F) {
	for _, s := range []struct {
		kind   uint8
		root   []byte
		size   uint64
		chunks []byte
	}{
		{0, nil, 0, []byte{2, 0, 0, 0, 0, 0, 0, 0}},
		{0, nil, 0, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}},
		{0, nil, 0, []byte{0, 0, 0, 0, 0, 0, 0, 0x80}},
		{1, nil, 0, []byte{0xff, 0xff}},
		{2, []byte{1}, 0, nil},
		{3, nil, 1 << 63, nil},
	} {
		f.Add(s.kind, s.root, s.size, s.chunks)
	}
	h := newHostile(f)
	carol := h.carol.id.ID
	n := index.ChunkCount(h.partial.Size)
	f.Fuzz(func(t *testing.T, kind uint8, root []byte, size uint64, chunks []byte) {
		root, size = h.pickRoot(root, size)
		var env *pb.Envelope
		switch kind % 4 {
		case 0:
			var idx []uint64
			for len(chunks) >= 8 {
				var v uint64
				for i := range 8 {
					v |= uint64(chunks[i]) << (8 * i)
				}
				idx, chunks = append(idx, v), chunks[8:]
			}
			env = &pb.Envelope{Msg: &pb.Envelope_HaveUpdate{HaveUpdate: &pb.HaveUpdate{
				RootHash: root, Size: size, Chunks: idx}}}
		case 1:
			env = &pb.Envelope{Msg: &pb.Envelope_HaveMap{HaveMap: &pb.HaveMap{
				RootHash: root, Size: size, Bitfield: chunks}}}
		case 2:
			env = &pb.Envelope{Msg: &pb.Envelope_HaveQuery{HaveQuery: &pb.HaveQuery{RootHash: root, Size: size}}}
		case 3:
			env = &pb.Envelope{Msg: &pb.Envelope_HaveCancel{HaveCancel: &pb.HaveCancel{RootHash: root, Size: size}}}
		}
		h.bob.m.HandleMessage(carol, env)
		if p := h.have(); p != nil {
			if int64(len(p.bits)) != (n+7)/8 {
				t.Fatalf("bitfield of %d bytes for %d chunks", len(p.bits), n)
			}
			if r := n % 8; r != 0 && p.bits[len(p.bits)-1]>>r != 0 {
				t.Fatalf("bits past the last chunk: %08b", p.bits[len(p.bits)-1])
			}
		}
	})
}

// FuzzChunkRequest sends a friend's chunk requests, aimed at a partial
// and an indexed file, to the uploader: each must get a reply, Bob must
// keep running, and he must never serve a chunk past the end of a file.
func FuzzChunkRequest(f *testing.F) {
	f.Add([]byte{}, uint64(0), uint64(0))
	f.Add([]byte{}, uint64(0), uint64(math.MaxUint64))
	f.Add([]byte{1}, uint64(0), uint64(1<<63+5))
	f.Add([]byte{1}, uint64(math.MaxUint64), uint64(0))
	f.Add(make([]byte, 32), uint64(index.ChunkSize), uint64(0))
	h := newHostile(f)
	f.Fuzz(func(t *testing.T, root []byte, size, i uint64) {
		root, size = h.pickRoot(root, size)
		got, err := h.chunkRequest(root, size, i)
		if err != nil {
			t.Fatalf("size %d index %d: %v", size, i, err)
		}
		if got == pb.TransferStatus_TRANSFER_OK && (size > math.MaxInt64 || i >= uint64(index.ChunkCount(int64(size)))) {
			t.Fatalf("served size %d index %d", size, i)
		}
	})
}
