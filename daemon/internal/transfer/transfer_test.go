// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/zeebo/blake3"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

func testLog() *slog.Logger {
	if os.Getenv("RELVIA_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.DiscardHandler)
}

// node is an in-process peer with a store, an uploader and a download
// manager.
type node struct {
	t      testing.TB
	dir    string
	id     *identity.Identity
	db     *store.Store
	pm     *peer.Manager
	up     *Uploader
	m      *Manager
	mgr    atomic.Pointer[Manager] // m, for callbacks on other goroutines
	limits *Limits
	share  store.Share // set with setShare once serving
	// hidePartial stops serving chunks of unfinished downloads.
	hidePartial atomic.Bool

	shareMu sync.Mutex

	// serve, if set, replaces the uploader for incoming streams.
	serve atomic.Pointer[func(identity.PeerID, *pb.Envelope, *quic.Stream)]
	// gate, while non-nil, holds chunk requests until it's closed.
	gate     atomic.Pointer[chan struct{}]
	held     atomic.Int64 // chunk requests waiting at the gate
	chunks   atomic.Int64 // chunk requests served
	stale    atomic.Int64
	complete chan string
}

func newNode(t testing.TB) *node {
	t.Helper()
	dir := t.TempDir()
	id, err := identity.LoadOrCreate(filepath.Join(dir, "identity-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(context.Background(), filepath.Join(dir, "relvia.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	n := &node{t: t, dir: dir, id: id, db: db, complete: make(chan string, 100), limits: NewLimits()}
	shareDir := filepath.Join(dir, "share")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	n.share = store.Share{Path: shareDir, Name: "Share", AllFriends: true, CreatedAt: time.Now()}
	if n.share.ID, err = db.AddShare(context.Background(), n.share); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	n.up = NewUploader(ctx, UploaderOptions{
		Log:   testLog(),
		Store: db,
		Shares: func() []store.Share {
			n.shareMu.Lock()
			defer n.shareMu.Unlock()
			return []store.Share{n.share}
		},
		// n.pm is made below.
		IsFriend: func(p identity.PeerID) bool { return n.pm.IsFriend(p) },
		Stale:    func(int64, string) { n.stale.Add(1) },
		Partial: func(p identity.PeerID, root []byte, size int64) (PartialFile, bool) {
			return n.mgr.Load().Partial(p, root, size)
		},
		Limits: n.limits,
	})
	t.Cleanup(n.up.Close)
	n.pm = peer.New(peer.Options{
		Log: testLog(), Identity: id, Store: db, Listen: "127.0.0.1:0", Name: "node",
		Features: []string{Feature, SwarmFeature},
		OnMessage: func(p identity.PeerID, env *pb.Envelope) {
			if m := n.mgr.Load(); m != nil {
				m.HandleMessage(p, env)
			}
		},
		OnStream: func(p identity.PeerID, first *pb.Envelope, st *quic.Stream) {
			if first.GetChunkRequest() != nil {
				g := n.gate.Load()
				if g != nil {
					n.held.Add(1)
					select {
					case <-*g:
					case <-st.Context().Done(): // the node or connection stopped
					}
				}
				n.chunks.Add(1)
				if g != nil {
					n.held.Add(-1) // after counting it: see TestResume
				}
			}
			if f := n.serve.Load(); f != nil {
				(*f)(p, first, st)
				return
			}
			if !n.up.HandleStream(p, first, st) {
				st.CancelRead(1)
				st.CancelWrite(1)
			}
		},
	})
	if err := n.pm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.pm.Stop)
	n.startManager()
	return n
}

// setShare changes the share's settings while the uploader may read them.
func (n *node) setShare(fn func(*store.Share)) {
	n.shareMu.Lock()
	defer n.shareMu.Unlock()
	fn(&n.share)
}

func (n *node) friends() []identity.PeerID {
	var out []identity.PeerID
	for _, f := range n.pm.Friends() {
		out = append(out, f.ID)
	}
	return out
}

func (n *node) startManager() {
	n.m = NewManager(context.Background(), ManagerOptions{
		Log: testLog(), Store: n.db, Peers: n.pm, Friends: n.friends,
		Completed:   func(path string, _ int64, _, _ []byte) { n.complete <- path },
		Limits:      n.limits,
		HasComplete: n.up.Has,
		PartialVisible: func(identity.PeerID, string) bool {
			return !n.hidePartial.Load()
		},
	})
	n.mgr.Store(n.m)
	if err := n.m.Start(); err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(n.m.Stop)
}

func (n *node) code() *identity.FriendCode {
	s, err := n.pm.FriendCode()
	if err != nil {
		n.t.Fatal(err)
	}
	fc, err := identity.ParseFriendCode(s)
	if err != nil {
		n.t.Fatal(err)
	}
	return fc
}

// connect befriends nodes pairwise and waits until they're online.
func connect(t testing.TB, a, b *node) {
	t.Helper()
	ctx := context.Background()
	if _, err := a.pm.AddFriend(ctx, b.code(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.pm.AddFriend(ctx, a.code(), ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "connected", func() bool {
		return a.pm.HasFeature(b.id.ID, Feature) && b.pm.HasFeature(a.id.ID, Feature)
	})
}

func eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// addFile writes a file into the node's share and indexes it.
func (n *node) addFile(rel string, data []byte) store.IndexedFile {
	n.t.Helper()
	p := filepath.Join(n.share.Path, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		n.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		n.t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		n.t.Fatal(err)
	}
	chunks := chunkHashes(data)
	st := index.StatOf(info)
	f := store.IndexedFile{ShareID: n.share.ID, RelPath: rel, Size: st.Size, MtimeNs: st.MtimeNs, FileID: st.FileID,
		RootHash: index.RootHash(int64(len(data)), chunks), ChunkHashes: chunks}
	if _, err := n.db.PutFiles(context.Background(), []store.IndexedFile{f}); err != nil {
		n.t.Fatal(err)
	}
	return f
}

func chunkHashes(data []byte) []byte {
	out := []byte{}
	for off := 0; off < len(data); off += index.ChunkSize {
		sum := blake3.Sum256(data[off:min(off+index.ChunkSize, len(data))])
		out = append(out, sum[:]...)
	}
	return out
}

func randomData(n int) []byte {
	b := make([]byte, n)
	r := rand.NewChaCha8([32]byte{byte(n), byte(n >> 8), byte(n >> 16)})
	r.Read(b)
	return b
}

// download queues a file from src into the node's "dl" folder.
func (n *node) download(src *node, f store.IndexedFile, name string) int64 {
	n.t.Helper()
	dl := filepath.Join(n.dir, "dl")
	got, err := n.m.Add(context.Background(), nil, []Request{{RootHash: f.RootHash, Size: f.Size, Name: name,
		Dir: dl, PartDir: filepath.Join(dl, IncompleteDir), Source: src.id.ID}})
	if err != nil {
		n.t.Fatal(err)
	}
	return got[0].ID
}

func (n *node) info(id int64) Info {
	in, ok := n.m.Get(id)
	if !ok {
		n.t.Fatalf("download %d gone", id)
	}
	return in
}

func (n *node) waitState(id int64, state string) Info {
	n.t.Helper()
	eventually(n.t, "download "+state, func() bool { return n.info(id).State == state })
	return n.info(id)
}

func checkFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: content differs (%d bytes, want %d)", path, len(got), len(want))
	}
}

func TestDownload(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	data := randomData(2*index.ChunkSize + 12345)
	big := alice.addFile("films/big.bin", data)
	empty := alice.addFile("empty.txt", nil)

	id := bob.download(alice, big, "big.bin")
	in := bob.waitState(id, StateCompleted)
	if in.Path != filepath.Join(bob.dir, "dl", "big.bin") || in.DoneBytes != int64(len(data)) || in.ChunksDone != 3 {
		t.Fatalf("completed: %+v", in)
	}
	checkFile(t, in.Path, data)
	if p := <-bob.complete; p != in.Path {
		t.Fatalf("Completed called with %s", p)
	}
	if _, err := os.Stat(filepath.Join(bob.dir, "dl", IncompleteDir)); !os.IsNotExist(err) {
		t.Fatalf("incomplete folder left behind: %v", err)
	}

	// The same name again gets a number; an empty file needs no transfer.
	id2 := bob.download(alice, big, "big.bin")
	if in := bob.waitState(id2, StateCompleted); filepath.Base(in.Path) != "big (1).bin" {
		t.Fatalf("second copy at %s", in.Path)
	}
	id3 := bob.download(alice, empty, "empty.txt")
	in = bob.waitState(id3, StateCompleted)
	checkFile(t, in.Path, nil)

	// Saved as completed.
	all, _ := bob.db.Downloads(context.Background())
	if len(all) != 3 || all[0].State != StateCompleted || all[0].Path == "" {
		t.Fatalf("stored: %+v", all)
	}
	if err := bob.m.Clear(); err != nil || len(bob.m.List()) != 0 {
		t.Fatalf("clear: %v %d", err, len(bob.m.List()))
	}
	checkFile(t, in.Path, nil) // clearing never touches the files
}

func TestUploadPermissionsAndStaleFiles(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	f := alice.addFile("a.bin", randomData(1000))
	ctx := context.Background()
	if _, err := fetchHashes(ctx, bob.pm, alice.id.ID, f.RootHash, f.Size); err != nil {
		t.Fatal(err)
	}
	// Someone who isn't a friend sees nothing, even of a share for all
	// friends.
	stranger, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if _, status := alice.up.lookup(stranger.ID, f.RootHash, f.Size); status != pb.TransferStatus_TRANSFER_NOT_FOUND {
		t.Fatalf("stranger: %v", status)
	}
	// Unknown content, and a share Bob can't see.
	if _, err := fetchHashes(ctx, bob.pm, alice.id.ID, make([]byte, 32), 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	alice.setShare(func(sh *store.Share) { sh.AllFriends = false })
	if _, err := fetchHashes(ctx, bob.pm, alice.id.ID, f.RootHash, f.Size); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden share: %v", err)
	}
	alice.setShare(func(sh *store.Share) { sh.Friends = []identity.PeerID{bob.id.ID} })
	if _, err := fetchHashes(ctx, bob.pm, alice.id.ID, f.RootHash, f.Size); err != nil {
		t.Fatalf("shared with Bob: %v", err)
	}

	// A file changed on disk isn't served, and is queued for indexing.
	p := filepath.Join(alice.share.Path, "a.bin")
	if err := os.WriteFile(p, randomData(1001), 0o644); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1000)
	err = fetchChunk(ctx, bob.pm, nil, alice.id.ID, f.RootHash, f.Size, 0, buf, f.ChunkHashes, nil)
	if !errors.Is(err, ErrUnavailable) || alice.stale.Load() == 0 {
		t.Fatalf("changed file: %v (stale %d)", err, alice.stale.Load())
	}
	// Same size and time, different bytes: caught by the chunk hash.
	g := alice.addFile("b.bin", randomData(2000))
	bp := filepath.Join(alice.share.Path, "b.bin")
	info := mustStat(t, bp)
	if err := os.WriteFile(bp, append(randomData(1999), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(bp, info.ModTime(), info.ModTime())
	if index.StatOf(mustStat(t, bp)) != index.StatOf(info) {
		t.Skip("can't restore the file's stat on this filesystem")
	}
	buf = make([]byte, 2000)
	if err := fetchChunk(ctx, bob.pm, nil, alice.id.ID, g.RootHash, g.Size, 0, buf, g.ChunkHashes, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("edited in place: %v", err)
	}

	ups := alice.up.Uploads()
	if len(ups) != 0 {
		t.Fatalf("uploads recorded without chunks sent: %+v", ups)
	}
}

func mustStat(t *testing.T, p string) os.FileInfo {
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// TestResume stops a download part-way and restarts the manager: only
// the missing chunks are fetched again.
func TestResume(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	const n = 12
	data := randomData(n * index.ChunkSize)
	f := alice.addFile("big.bin", data)

	gate := make(chan struct{})
	alice.gate.Store(&gate)
	id := bob.download(alice, f, "big.bin")
	// Let a few chunks through, then hold the rest.
	for range 4 {
		gate <- struct{}{}
	}
	eventually(t, "4 chunks", func() bool { return bob.info(id).ChunksDone == 4 })
	eventually(t, "Alice as the source", func() bool { return bob.info(id).Current == alice.id.ID })
	if in := bob.info(id); in.State != StateActive || in.Status != StatusDownloading || in.Sources != 1 {
		t.Fatalf("running: %+v", in)
	}
	bob.m.Stop() // waits for the run, which saves its progress
	close(gate)
	alice.gate.Store(nil)
	// Requests Bob sent before stopping were held at the gate: let them
	// count themselves before counting what the restart fetches.
	eventually(t, "held requests released", func() bool { return alice.held.Load() == 0 })
	saved, _ := bob.db.Downloads(context.Background())
	if bitfield(saved[0].Have).count() != 4 || saved[0].State != StateQueued || saved[0].DoneBytes != 4*index.ChunkSize {
		t.Fatalf("saved: %+v", saved[0])
	}
	served := alice.chunks.Load()

	bob.startManager()
	in := bob.waitState(id, StateCompleted)
	checkFile(t, in.Path, data)
	if again := alice.chunks.Load() - served; again != n-4 {
		t.Fatalf("fetched %d chunks after the restart, want %d", again, n-4)
	}
	ups := alice.up.Uploads()
	if len(ups) != 1 || ups[0].Peer != bob.id.ID || ups[0].Bytes < int64(len(data)) || ups[0].Name != "big.bin" {
		t.Fatalf("uploads: %+v", ups)
	}
}

// TestPartFileReused: a part file left from a cancelled download is
// checked and its good chunks kept.
func TestPartFileReused(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	data := randomData(5*index.ChunkSize + 7)
	f := alice.addFile("x.bin", data)
	part := filepath.Join(bob.dir, "dl", IncompleteDir, hex.EncodeToString(f.RootHash)+".part")
	os.MkdirAll(filepath.Dir(part), 0o755)
	// Chunks 0 and 1 right, chunk 2 damaged, the rest missing.
	old := append([]byte{}, data[:3*index.ChunkSize]...)
	old[2*index.ChunkSize+5] ^= 0xff
	if err := os.WriteFile(part, old, 0o644); err != nil {
		t.Fatal(err)
	}
	id := bob.download(alice, f, "x.bin")
	in := bob.waitState(id, StateCompleted)
	checkFile(t, in.Path, data)
	if got := alice.chunks.Load(); got != 4 {
		t.Fatalf("fetched %d chunks, want 4", got)
	}
}

// TestDamagedSource: a friend sending bad chunks is dropped and another
// friend with the file takes over; the result is intact.
func TestDamagedSource(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, carol, bob)
	data := randomData(16 * index.ChunkSize)
	f := alice.addFile("x.bin", data)
	carol.addFile("x.bin", data)
	// Bob's copy of Carol's list says she has it too.
	if err := bob.db.ApplyRemoteChanges(context.Background(), carol.id.ID, []store.RemoteChange{{RemoteFile: store.RemoteFile{
		ShareID: 1, Name: "x.bin", Size: f.Size, RootHash: f.RootHash}}}); err != nil {
		t.Fatal(err)
	}
	// Alice serves real hash lists but garbage chunks.
	bad := func(p identity.PeerID, first *pb.Envelope, st *quic.Stream) {
		req := first.GetChunkRequest()
		if req == nil {
			alice.up.HandleStream(p, first, st)
			return
		}
		reply(st, &pb.Envelope{Msg: &pb.Envelope_ChunkReply{ChunkReply: &pb.ChunkReply{}}})
		st.Write(make([]byte, chunkLen(int64(req.Size), int64(req.Index))))
		st.Close()
		st.CancelRead(0)
	}
	alice.serve.Store(&bad)
	id := bob.download(alice, f, "x.bin")
	in := bob.waitState(id, StateCompleted)
	checkFile(t, in.Path, data)
	if carol.chunks.Load() == 0 {
		t.Fatal("Carol wasn't used")
	}
	bob.m.mu.Lock()
	strikes := bob.m.jobs[id].strikes[alice.id.ID]
	bob.m.mu.Unlock()
	if strikes < maxStrikes {
		t.Fatalf("strikes %d", strikes)
	}
}

func TestPauseResumeCancel(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	data := randomData(4 * index.ChunkSize)
	f := alice.addFile("x.bin", data)
	gate := make(chan struct{})
	alice.gate.Store(&gate)
	defer close(gate)

	id := bob.download(alice, f, "x.bin")
	gate <- struct{}{}
	eventually(t, "a chunk", func() bool { return bob.info(id).ChunksDone == 1 })
	if err := bob.m.Pause([]int64{id}); err != nil {
		t.Fatal(err)
	}
	if in := bob.info(id); in.State != StatePaused || in.BytesPerSec != 0 || in.Current != (identity.PeerID{}) {
		t.Fatalf("paused: %+v", in)
	}
	in := bob.info(id)
	if _, err := os.Stat(in.PartPath); err != nil {
		t.Fatalf("part file: %v", err)
	}
	if err := bob.m.Resume([]int64{id}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "running again", func() bool { return bob.info(id).State == StateActive })
	if err := bob.m.Cancel([]int64{id}, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := bob.m.Get(id); ok {
		t.Fatal("still listed")
	}
	if _, err := os.Stat(in.PartPath); !os.IsNotExist(err) {
		t.Fatalf("part file kept: %v", err)
	}
	if err := bob.m.Pause([]int64{id}); !errors.Is(err, ErrUnknown) {
		t.Fatalf("pause unknown: %v", err)
	}
}

// TestQueue: only MaxActive downloads run; the rest wait their turn, in
// the order set by Move.
func TestQueue(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	bob.m.SetMaxActive(1)
	gate := make(chan struct{})
	alice.gate.Store(&gate)
	var ids []int64
	var files [][]byte
	for i := range 3 {
		d := randomData(index.ChunkSize + i)
		files = append(files, d)
		ids = append(ids, bob.download(alice, alice.addFile("f"+string(rune('a'+i)), d), "f"))
	}
	eventually(t, "first running", func() bool { return bob.info(ids[0]).State == StateActive })
	if bob.info(ids[1]).State != StateQueued || bob.info(ids[2]).State != StateQueued {
		t.Fatal("more than one running")
	}
	if a := bob.m.Active(); len(a) != 1 || a[0].ID != ids[0] || a[0].State != StateActive {
		t.Fatalf("Active while one runs: %+v", a)
	}
	if err := bob.m.Move([]int64{ids[2]}, MoveTop); err != nil {
		t.Fatal(err)
	}
	if l := bob.m.List(); l[0].ID != ids[2] || l[0].Position != 1 || l[2].ID != ids[1] {
		t.Fatalf("order after move: %d %d %d", l[0].ID, l[1].ID, l[2].ID)
	}
	close(gate)
	alice.gate.Store(nil)
	for i, id := range ids {
		checkFile(t, bob.waitState(id, StateCompleted).Path, files[i])
	}
	eventually(t, "nothing active", func() bool { return len(bob.m.Active()) == 0 })
}

// TestWaitingForSource: a download from an offline friend waits, and
// starts when they come online.
func TestWaitingForSource(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	data := randomData(1500)
	f := alice.addFile("x.bin", data)
	alice.pm.Stop()
	eventually(t, "Alice offline", func() bool { return !bob.pm.HasFeature(alice.id.ID, Feature) })
	id := bob.download(alice, f, "x.bin")
	eventually(t, "waiting", func() bool { return bob.info(id).Status == StatusWaiting })
	if in := bob.info(id); in.State != StateQueued {
		t.Fatalf("waiting: %+v", in)
	}
}

// TestSourceLeavesWhileSlotsFull: when the only source of a running
// download goes offline and another download takes its slot, it waits for
// a source, without the transport error from the friend who went away.
func TestSourceLeavesWhileSlotsFull(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, carol, bob)
	bob.m.SetMaxActive(1)
	for _, n := range []*node{alice, carol} {
		gate := make(chan struct{})
		n.gate.Store(&gate)
		t.Cleanup(func() { close(gate) })
	}
	a := alice.addFile("a.bin", randomData(3*index.ChunkSize))
	c := carol.addFile("c.bin", randomData(3*index.ChunkSize+1))
	ida := bob.download(alice, a, "a.bin")
	idc := bob.download(carol, c, "c.bin")
	eventually(t, "a requesting chunks", func() bool { return alice.held.Load() > 0 })

	alice.pm.Stop()
	eventually(t, "c running", func() bool { return bob.info(idc).State == StateActive })
	eventually(t, "a waiting", func() bool {
		in := bob.info(ida)
		return in.State == StateQueued && in.Status == StatusWaiting && in.Error == ""
	})
}
