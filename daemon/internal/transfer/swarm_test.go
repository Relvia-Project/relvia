// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// listHas records in n's copy of src's file list that src has f.
func (n *node) listHas(src *node, f store.IndexedFile) {
	n.t.Helper()
	if err := n.db.ApplyRemoteChanges(context.Background(), src.id.ID, []store.RemoteChange{{RemoteFile: store.RemoteFile{
		ShareID: 1, Name: "f" + strconv.Itoa(int(f.Size)), Size: f.Size, RootHash: f.RootHash}}}); err != nil {
		n.t.Fatal(err)
	}
}

// TestSwarmSpeed is the exit test: with several sources each capped, the
// download runs at about the sum of the caps, and every source is used.
// RELVIA_SWARM_SOURCES and RELVIA_SWARM_CAP (MiB/s) change the setup.
func TestSwarmSpeed(t *testing.T) {
	sources, capMiB := 3, 4
	if v, err := strconv.Atoi(os.Getenv("RELVIA_SWARM_SOURCES")); err == nil && v > 0 {
		sources = v
	}
	if v, err := strconv.Atoi(os.Getenv("RELVIA_SWARM_CAP")); err == nil && v > 0 {
		capMiB = v
	}
	bob := newNode(t)
	// About three seconds' worth at the combined cap.
	data := randomData(3 * sources * capMiB * index.ChunkSize)
	var srcs []*node
	var f store.IndexedFile
	for range sources {
		s := newNode(t)
		connect(t, s, bob)
		f = s.addFile("big.bin", data)
		s.limits.SetOverall(Limit(capMiB)<<20, 0)
		srcs = append(srcs, s)
	}
	for _, s := range srcs[1:] {
		bob.listHas(s, f)
	}

	start := time.Now()
	id := bob.download(srcs[0], f, "big.bin")
	eventually(t, "all sources in use", func() bool {
		in := bob.info(id)
		return in.Sources == sources || in.State == StateCompleted
	})
	d, _ := bob.m.Detail(id, 16)
	if len(d.Map) != 16 || len(d.Sources) != sources {
		t.Fatalf("detail: %d cells, %d sources", len(d.Map), len(d.Sources))
	}
	in := bob.waitState(id, StateCompleted)
	elapsed := time.Since(start)
	checkFile(t, in.Path, data)

	rate := float64(len(data)) / elapsed.Seconds() / (1 << 20)
	want := float64(sources * capMiB)
	t.Logf("%d sources capped at %d MiB/s: %.1f MiB in %v = %.1f MiB/s (%.0f%% of %v MiB/s)",
		sources, capMiB, float64(len(data))/(1<<20), elapsed.Round(time.Millisecond), rate, 100*rate/want, want)
	for i, s := range srcs {
		t.Logf("source %d served %d chunks", i, s.chunks.Load())
		if s.chunks.Load() == 0 {
			t.Errorf("source %d wasn't used", i)
		}
	}
	if rate < 0.75*want {
		if testing.Short() {
			// A slow runner under -race can't keep up with the cap; the
			// sources above were still all used.
			t.Logf("%.1f MiB/s is under 75%% of the combined cap %v MiB/s (not checked with -short)", rate, want)
			return
		}
		t.Fatalf("%.1f MiB/s is under 75%% of the combined cap %v MiB/s", rate, want)
	}
}

// TestPartialSource: Carol downloads a file Bob is still downloading from
// Alice, and gets chunks from Bob as well as Alice. With Alice gone, both
// finish from each other's chunks only if together they have everything,
// so Alice stays online here; the point is that Bob serves.
func TestPartialSource(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, alice, carol)
	connect(t, bob, carol)
	const n = 24
	data := randomData(n * index.ChunkSize)
	f := alice.addFile("big.bin", data)

	gate := make(chan struct{})
	alice.gate.Store(&gate)
	idB := bob.download(alice, f, "big.bin")
	for range n / 2 {
		gate <- struct{}{}
	}
	eventually(t, "half of it at Bob", func() bool { return bob.info(idB).ChunksDone == n/2 })

	// Carol starts; Alice is held, so Bob's half can only come from Bob.
	idC := carol.download(alice, f, "big.bin")
	eventually(t, "Bob's half at Carol", func() bool { return carol.info(idC).ChunksDone >= n/2 })
	if bob.chunks.Load() < n/2 {
		t.Fatalf("Bob served %d chunks", bob.chunks.Load())
	}
	ups := bob.up.Uploads()
	if len(ups) != 1 || !ups[0].Partial || ups[0].Peer != carol.id.ID {
		t.Fatalf("Bob's uploads: %+v", ups)
	}
	d, _ := carol.m.Detail(idC, n)
	if len(d.Peers) == 0 || d.Peers[0] != bob.id.ID {
		t.Fatalf("Carol's chunk origins: %v", d.Peers)
	}

	close(gate)
	alice.gate.Store(nil)
	checkFile(t, bob.waitState(idB, StateCompleted).Path, data)
	checkFile(t, carol.waitState(idC, StateCompleted).Path, data)
}

// TestHiddenPartial: chunks of a download aren't served to friends who
// couldn't see the finished file.
func TestHiddenPartial(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, alice, carol)
	connect(t, bob, carol)
	bob.hidePartial.Store(true)
	data := randomData(8 * index.ChunkSize)
	f := alice.addFile("big.bin", data)
	gate := make(chan struct{})
	alice.gate.Store(&gate)
	defer close(gate)
	idB := bob.download(alice, f, "big.bin")
	for range 4 {
		gate <- struct{}{}
	}
	eventually(t, "half at Bob", func() bool { return bob.info(idB).ChunksDone == 4 })
	carol.download(alice, f, "big.bin")
	time.Sleep(1500 * time.Millisecond)
	if got := bob.chunks.Load(); got != 0 {
		t.Fatalf("Bob served %d chunks", got)
	}
}

// TestDiscoveryByQuery: a friend whose list we haven't got (or that
// doesn't list the file) is found as a source by asking.
func TestDiscoveryByQuery(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, carol, bob)
	data := randomData(8 * index.ChunkSize)
	f := alice.addFile("big.bin", data)
	carol.addFile("big.bin", data)
	gate := make(chan struct{})
	alice.gate.Store(&gate) // Alice never serves
	defer close(gate)
	id := bob.download(alice, f, "big.bin")
	checkFile(t, bob.waitState(id, StateCompleted).Path, data)
	if carol.chunks.Load() < 8 {
		t.Fatalf("Carol served %d chunks", carol.chunks.Load())
	}
}

// TestSlowSource: a source that stops answering doesn't hold up the end of
// the download.
func TestSlowSource(t *testing.T) {
	alice, bob, carol := newNode(t), newNode(t), newNode(t)
	connect(t, alice, bob)
	connect(t, carol, bob)
	data := randomData(12 * index.ChunkSize)
	f := alice.addFile("big.bin", data)
	carol.addFile("big.bin", data)
	bob.listHas(carol, f)
	// Alice answers two chunk requests quickly, then sits on the rest.
	var served atomic.Int64
	stall := make(chan struct{})
	defer close(stall)
	slow := func(p identity.PeerID, first *pb.Envelope, st *quic.Stream) {
		if first.GetChunkRequest() != nil {
			if served.Add(1) > 2 {
				<-stall
				st.CancelWrite(1)
				return
			}
		}
		alice.up.HandleStream(p, first, st)
	}
	alice.serve.Store(&slow)
	start := time.Now()
	id := bob.download(alice, f, "big.bin")
	checkFile(t, bob.waitState(id, StateCompleted).Path, data)
	if el := time.Since(start); el > 15*time.Second {
		t.Fatalf("took %v", el)
	}
}

func TestSlotsFair(t *testing.T) {
	s := newSlots(4)
	ctx := context.Background()
	var a, b identity.PeerID
	a[0], b[0] = 1, 2
	for range 4 {
		if !s.acquire(ctx, a) {
			t.Fatal("a refused")
		}
	}
	got := make(chan identity.PeerID, 10)
	waitFor := func(p identity.PeerID) {
		go func() {
			if s.acquire(ctx, p) {
				got <- p
			}
		}()
	}
	// a queues two more, then b one: b is served first, since a holds
	// more than its share.
	waitFor(a)
	waitFor(a)
	time.Sleep(50 * time.Millisecond)
	waitFor(b)
	time.Sleep(50 * time.Millisecond)
	s.release(a)
	if p := <-got; p != b {
		t.Fatal("a got the freed slot before b")
	}
	// a is at 3 of 4, over its share of 2 while b wants slots: nothing
	// for a until it's down to its share.
	s.release(a)
	select {
	case <-got:
		t.Fatal("a got a slot above its share")
	case <-time.After(50 * time.Millisecond):
	}
	s.release(a)
	if p := <-got; p != a {
		t.Fatal("expected a")
	}

	// A full queue is refused at once.
	c := newSlots(1)
	c.acquire(ctx, a)
	cctx, cancel := context.WithCancel(ctx)
	for range maxQueued {
		go c.acquire(cctx, a)
	}
	time.Sleep(50 * time.Millisecond)
	if c.acquire(ctx, a) {
		t.Fatal("acquired beyond the queue")
	}
	cancel()
}

func TestLimits(t *testing.T) {
	l := NewLimits()
	var p identity.PeerID
	ctx := context.Background()
	start := time.Now()
	for range 64 {
		l.wait(ctx, p, true, piece) // 1 MiB, unlimited
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("unlimited waits")
	}
	l.SetFriend(p, 2<<20, 0)
	start = time.Now()
	for range 64 {
		l.wait(ctx, p, true, piece)
	}
	if el := time.Since(start); el < 350*time.Millisecond || el > 900*time.Millisecond {
		t.Fatalf("1 MiB at 2 MiB/s took %v", el)
	}
	l.SetFriend(p, 0, 0)
	l.SetOverall(0, 1<<20)
	start = time.Now()
	for range 32 {
		l.wait(ctx, p, false, piece)
	}
	if el := time.Since(start); el < 350*time.Millisecond {
		t.Fatalf("512 KiB at 1 MiB/s took %v", el)
	}
}

// TestSequentialPick: rarest-first normally, lowest first in sequential
// mode, also when a source has only part of the file.
func TestSequentialPick(t *testing.T) {
	const n = 16
	j := newJob(store.Download{})
	j.have = newBitfield(n)
	s := &swarm{j: j, n: n, left: n, inflight: map[int64][]*chunkReq{}}
	for i := range int64(n) {
		s.missing = append(s.missing, i)
	}
	full := &source{complete: true}
	half := &source{bits: newBitfield(n)}
	for i := range int64(n / 2) {
		half.bits.set(i)
	}
	srcs := []*source{full, half}
	now := time.Now()
	if i := s.pick(full, srcs, now); i < n/2 {
		t.Fatalf("rarest first picked %d", i)
	}
	j.sequential.Store(true)
	if i := s.pick(full, srcs, now); i != 0 {
		t.Fatalf("sequential picked %d", i)
	}
	s.inflight[0] = []*chunkReq{{src: full, start: now}}
	j.have.set(1)
	if i := s.pick(half, srcs, now); i != 2 {
		t.Fatalf("sequential picked %d after 0 requested and 1 had", i)
	}
	// A partial source skips chunks it doesn't have.
	for i := range int64(n / 2) {
		j.have.set(i)
	}
	delete(s.inflight, 0)
	if i := s.pick(half, srcs, now); i != -1 {
		t.Fatalf("partial source picked %d", i)
	}
	if i := s.pick(full, srcs, now); i != n/2 {
		t.Fatalf("sequential picked %d after the first half", i)
	}
}

// pickSwarm is a swarm of n missing chunks, for picking only.
func pickSwarm(n int64) *swarm {
	j := newJob(store.Download{})
	j.have = newBitfield(n)
	s := &swarm{j: j, n: n, left: n, inflight: map[int64][]*chunkReq{}}
	for i := range n {
		s.missing = append(s.missing, i)
	}
	return s
}

// partialSource has the chunks keep picks.
func partialSource(n int64, keep func(int64) bool) *source {
	src := &source{bits: newBitfield(n)}
	for i := range n {
		if keep(i) {
			src.bits.set(i)
		}
	}
	return src
}

// pickAll downloads every chunk through pick, one source after the
// other, and returns the chunks in the order picked.
func pickAll(t testing.TB, s *swarm, srcs []*source) []int64 {
	now := time.Now()
	var order []int64
	for s.left > 0 {
		s.compact()
		got := false
		for _, src := range srcs {
			i := src.pick(s, srcs, now)
			if i < 0 {
				continue
			}
			if s.had(i) {
				t.Fatalf("picked chunk %d twice", i)
			}
			s.j.have.set(i)
			s.left--
			order = append(order, i)
			got = true
		}
		if !got {
			t.Fatalf("nothing picked with %d chunks left", s.left)
		}
	}
	return order
}

// pick is s.pick for src (so pickAll reads naturally).
func (src *source) pick(s *swarm, srcs []*source, now time.Time) int64 {
	return s.pick(src, srcs, now)
}

// TestRarestPick: the rarest chunks come first, a source with only a few
// chunks far down the file still finds them, and every chunk comes once.
func TestRarestPick(t *testing.T) {
	const n = 40_000
	// Two friends with the whole file and one with the even chunks: the
	// odd ones are rarer.
	s := pickSwarm(n)
	a, b := &source{complete: true}, &source{complete: true}
	even := partialSource(n, func(i int64) bool { return i%2 == 0 })
	order := pickAll(t, s, []*source{a, b, even})
	if len(order) != n {
		t.Fatalf("%d chunks picked, want %d", len(order), n)
	}
	// Each round the complete sources pick first, then the even one. The
	// complete ones take rare chunks while there are any; the even one
	// only has common ones.
	for k, i := range order[:n/2] {
		if k%3 != 2 && i%2 == 0 {
			t.Fatalf("pick %d by a complete source was the common chunk %d", k, i)
		}
	}

	// A friend with only the last chunk, beyond what one pick looks at:
	// it gets it within a few picks, and an unfinished scan doesn't count
	// as the endgame (it would duplicate requests).
	s = pickSwarm(n)
	last := partialSource(n, func(i int64) bool { return i == n-1 })
	srcs := []*source{{complete: true}, last}
	now := time.Now()
	got := int64(-1)
	for range n/rarestScan + 1 {
		if got = s.pick(last, srcs, now); got >= 0 {
			break
		}
	}
	if got != n-1 {
		t.Fatalf("the sparse source picked %d", got)
	}
}

// BenchmarkRarestPick: picking every chunk of a 20 GiB and a 200 GiB file
// from two friends with all of it and two with part of it.
func BenchmarkRarestPick(b *testing.B) {
	for _, gib := range []int64{20, 200} {
		n := gib << 10 // 1 MiB chunks
		b.Run(fmt.Sprintf("%dGiB", gib), func(b *testing.B) {
			for b.Loop() {
				s := pickSwarm(n)
				srcs := []*source{{complete: true}, {complete: true},
					partialSource(n, func(i int64) bool { return i%2 == 0 }),
					partialSource(n, func(i int64) bool { return i%3 == 0 })}
				pickAll(b, s, srcs)
			}
		})
	}
}

func TestSchedule(t *testing.T) {
	at := func(day time.Weekday, hm int) time.Time {
		// 2026-12-13 is a Sunday.
		return time.Date(2026, 12, 13+int(day), hm/100, hm%100, 0, 0, time.Local)
	}
	weekdays := uint8(0b0111110)
	for _, c := range []struct {
		s    Schedule
		t    time.Time
		want bool
	}{
		{Schedule{From: 0, To: 0, Days: AllDays}, at(time.Monday, 1200), false}, // off
		{Schedule{Enabled: true, From: 9 * 60, To: 17 * 60, Days: weekdays}, at(time.Monday, 900), true},
		{Schedule{Enabled: true, From: 9 * 60, To: 17 * 60, Days: weekdays}, at(time.Monday, 1700), false},
		{Schedule{Enabled: true, From: 9 * 60, To: 17 * 60, Days: weekdays}, at(time.Sunday, 1200), false},
		// 22:00–07:00 on weekdays: Friday night into Saturday morning counts,
		// Sunday night doesn't, Monday morning doesn't.
		{Schedule{Enabled: true, From: 22 * 60, To: 7 * 60, Days: weekdays}, at(time.Friday, 2300), true},
		{Schedule{Enabled: true, From: 22 * 60, To: 7 * 60, Days: weekdays}, at(time.Saturday, 630), true},
		{Schedule{Enabled: true, From: 22 * 60, To: 7 * 60, Days: weekdays}, at(time.Sunday, 2300), false},
		{Schedule{Enabled: true, From: 22 * 60, To: 7 * 60, Days: weekdays}, at(time.Monday, 630), false},
		{Schedule{Enabled: true, From: 22 * 60, To: 7 * 60, Days: weekdays}, at(time.Tuesday, 1200), false},
		{Schedule{Enabled: true, From: 60, To: 60, Days: 1 << time.Saturday}, at(time.Saturday, 0), true},
	} {
		if got := c.s.Active(c.t); got != c.want {
			t.Errorf("%+v at %v: %v", c.s, c.t, got)
		}
	}
}
