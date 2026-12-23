// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// pipeStream is a relayStream over one end of a net.Pipe.
type pipeStream struct{ net.Conn }

func (p pipeStream) CancelRead(quic.StreamErrorCode)  { p.Conn.Close() }
func (p pipeStream) CancelWrite(quic.StreamErrorCode) { p.Conn.Close() }

func pipePair() (*relayPacketConn, *relayPacketConn) {
	x, y := net.Pipe()
	a := newRelayPacketConn(pipeStream{x}, relayAddr{}, relayAddr{})
	b := newRelayPacketConn(pipeStream{y}, relayAddr{}, relayAddr{})
	return a, b
}

func TestRelayPacketConn(t *testing.T) {
	a, b := pipePair()
	defer a.Close()
	defer b.Close()
	buf := make([]byte, 4096)

	// Packets arrive whole and in order.
	for i := range 10 {
		pkt := bytes.Repeat([]byte{byte(i)}, 100+i*100)
		if _, err := a.WriteTo(pkt, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 10 {
		n, _, err := b.ReadFrom(buf)
		if err != nil {
			t.Fatal(err)
		}
		if want := bytes.Repeat([]byte{byte(i)}, 100+i*100); !bytes.Equal(buf[:n], want) {
			t.Fatalf("packet %d: %d bytes", i, n)
		}
	}

	// Too large to send: dropped, not an error.
	if n, err := a.WriteTo(make([]byte, maxRelayPacket+1), nil); err != nil || n != maxRelayPacket+1 {
		t.Fatalf("large packet: %d, %v", n, err)
	}
	if a.dropped.Load() != 1 {
		t.Fatalf("dropped %d", a.dropped.Load())
	}

	// A deadline in the past fails at once; a later one interrupts a
	// waiting read; clearing it lets reads wait again.
	b.SetReadDeadline(time.Now().Add(-time.Second))
	if _, _, err := b.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("past deadline: %v", err)
	}
	b.SetReadDeadline(time.Time{})
	errc := make(chan error, 1)
	go func() {
		_, _, err := b.ReadFrom(buf)
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond)
	b.SetReadDeadline(time.Now()) // as quic.Transport.Close does
	select {
	case err := <-errc:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("moved deadline: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a moved deadline didn't interrupt the read")
	}
	b.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	start := time.Now()
	if _, _, err := b.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) < 50*time.Millisecond {
		t.Fatalf("timed deadline: %v after %v", err, time.Since(start))
	}
	b.SetReadDeadline(time.Time{})

	// Packets queued before Close are still delivered, then the far end
	// sees the stream end.
	a.WriteTo([]byte("last"), nil)
	a.Close()
	n, _, err := b.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "last" {
		t.Fatalf("after close: %q, %v", buf[:n], err)
	}
	if _, _, err := b.ReadFrom(buf); err == nil {
		t.Fatal("read after the far end closed")
	}
	if _, err := a.WriteTo([]byte("x"), nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("write after close: %v", err)
	}
	select {
	case <-a.closed():
	case <-time.After(2 * time.Second):
		t.Fatal("closed not signalled")
	}
}

func TestRelayPacketConnDropsWhenFull(t *testing.T) {
	x, y := net.Pipe()
	defer y.Close()
	c := newRelayPacketConn(pipeStream{x}, relayAddr{}, relayAddr{})
	defer c.Close()
	// Nobody reads the far end, so the writer blocks and the queue fills.
	start := time.Now()
	for range relayQueue * 3 {
		if _, err := c.WriteTo(make([]byte, 1000), nil); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) > time.Second {
		t.Fatal("WriteTo blocked")
	}
	if c.dropped.Load() < relayQueue {
		t.Fatalf("dropped only %d", c.dropped.Load())
	}
}

func TestRelayPacketConnBadFrame(t *testing.T) {
	x, y := net.Pipe()
	c := newRelayPacketConn(pipeStream{x}, relayAddr{}, relayAddr{})
	defer c.Close()
	go y.Write([]byte{0xff, 0xff})
	if _, _, err := c.ReadFrom(make([]byte, 4096)); !errors.Is(err, errRelayFrame) {
		t.Fatalf("got %v", err)
	}
}

// dialBlock refuses direct dials to the ports of some nodes, so only a
// relay can connect them.
type dialBlock struct {
	mu    sync.Mutex
	ports map[uint16]bool
	// relayed is what relayTrio's Bob reports as relayed.
	relayed atomic.Int64
}

func (b *dialBlock) opt(o *Options) {
	o.canDial = func(ap netip.AddrPort) bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return !b.ports[ap.Port()]
	}
}

func (b *dialBlock) block(nodes ...*node) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ports == nil {
		b.ports = map[uint16]bool{}
	}
	for _, n := range nodes {
		b.ports[netip.MustParseAddrPort(n.m.ListenAddress()).Port()] = true
	}
}

func (b *dialBlock) clear() {
	b.mu.Lock()
	b.ports = nil
	b.mu.Unlock()
}

// echoStreams makes a node echo every stream a friend opens.
func echoStreams(o *Options) {
	o.OnStream = func(_ identity.PeerID, first *pb.Envelope, st *quic.Stream) {
		defer st.Close()
		if WriteFrame(st, first) == nil {
			io.Copy(st, st)
		}
	}
}

func both(fns ...func(*Options)) func(*Options) {
	return func(o *Options) {
		for _, f := range fns {
			f(o)
		}
	}
}

// relayTrio starts Alice and Carol, who can't dial each other, and Bob,
// friends with both, relaying when relay is set.
func relayTrio(t *testing.T, relay bool, limit int64) (a, b, c *node, blk *dialBlock) {
	blk = &dialBlock{}
	a = newNodeWith(t, "Alice", false, both(blk.opt, echoStreams))
	c = newNodeWith(t, "Carol", false, both(blk.opt, echoStreams))
	b = newNodeWith(t, "Bob", false, func(o *Options) {
		o.Relay, o.RelayLimit = relay, limit
		o.Relayed = func(n int) { blk.relayed.Add(int64(n)) }
	})
	blk.block(a, c)
	a.add(b)
	b.add(a)
	b.add(c)
	c.add(b)
	connected(t, a, b)
	connected(t, b, c)
	a.addNoAddr(c)
	c.addNoAddr(a)
	return a, b, c, blk
}

// echo sends n random bytes over a new stream to a friend and checks they
// come back.
func echo(t *testing.T, from, to *node, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := from.m.OpenStream(ctx, to.id.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer st.CancelRead(0)
	st.SetDeadline(time.Now().Add(30 * time.Second))
	if err := WriteFrame(st, &pb.Envelope{Msg: &pb.Envelope_Ping{Ping: &pb.Ping{Nonce: 7}}}); err != nil {
		t.Fatal(err)
	}
	if env, err := ReadFrame(st); err != nil || env.GetPing().GetNonce() != 7 {
		t.Fatalf("first frame: %v, %v", env, err)
	}
	data := make([]byte, n)
	rand.Read(data)
	go func() {
		st.Write(data)
		st.Close()
	}()
	got, err := io.ReadAll(st)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("echoed %d of %d bytes, or different", len(got), n)
	}
}

func TestRelay(t *testing.T) {
	a, b, c, blk := relayTrio(t, true, 0)
	waitFor(t, "relayed", 30*time.Second, func() bool { return online(a, c) })
	connected(t, a, c) // both tried the relay: let the duplicate settle
	for _, s := range []FriendStatus{a.state(c), c.state(a)} {
		if s.Via != "relayed" || s.RelayedBy != b.id.ID {
			t.Fatalf("via %q by %v", s.Via, s.RelayedBy)
		}
		if s.Address != "" {
			t.Fatalf("address %q", s.Address)
		}
	}
	// A relayed connection is no observation of where we are.
	if s := a.m.session(c.id.ID); s.observed.IsValid() {
		t.Fatalf("observed %v", s.observed)
	}
	// It carries streams like any other, both ways.
	echo(t, a, c, 1<<20)
	echo(t, c, a, 100<<10)
	st := b.m.RelayStatus()
	if !st.Enabled || len(st.Circuits) == 0 {
		t.Fatalf("relay status %+v", st)
	}
	if ci := st.Circuits[0]; ci.Bytes < 1<<20 || !(ci.From == a.id.ID && ci.To == c.id.ID || ci.From == c.id.ID && ci.To == a.id.ID) {
		t.Fatalf("circuit %+v", ci)
	}
	// The echoes went there and back, each byte counted once although it
	// crosses Bob's connection twice.
	const echoed = 2 * (1<<20 + 100<<10)
	waitFor(t, "relayed bytes counted", 10*time.Second, func() bool { return blk.relayed.Load() >= echoed })
	if n := blk.relayed.Load(); n > echoed*3/2 {
		t.Fatalf("%d bytes counted for %d relayed", n, echoed)
	}
	// Bob's last address for each stays a real one.
	if la := a.state(c).LastAddr; la != "" {
		t.Fatalf("last address %q", la)
	}

	// Bob stops relaying: his status drops the circuits at once (their
	// handlers wind down after), and the session closes.
	b.m.SetRelay(false)
	if n := len(b.m.RelayStatus().Circuits); n != 0 {
		t.Fatalf("%d circuits left", n)
	}
	waitFor(t, "relay closed", 10*time.Second, func() bool { return !online(a, c) && !online(c, a) })
	// Alice may see the session close before she hears that Bob stopped
	// relaying. An attempt in between would still ask him.
	waitFor(t, "Alice knows Bob stopped relaying", 10*time.Second, func() bool {
		s := a.m.session(b.id.ID)
		return s != nil && !s.relays.Load()
	})
	// Next attempt now, not relayEvery after the last one.
	a.m.mu.Lock()
	fc := a.m.friends[c.id.ID]
	fc.relayAt = time.Time{}
	select {
	case fc.wake <- struct{}{}:
	default:
	}
	a.m.mu.Unlock()
	waitFor(t, "unreachable explains relaying", 20*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		f := a.m.friends[c.id.ID]
		return f.relayTried && !f.relayFound && f.relayHelpers == 0
	})
}

func TestRelayTurnedOn(t *testing.T) {
	a, b, c, _ := relayTrio(t, false, 0)
	waitFor(t, "relay tried", 30*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		f := a.m.friends[c.id.ID]
		return f.relayTried && f.relayHelpers == 0
	})
	if online(a, c) {
		t.Fatal("connected although Bob doesn't relay")
	}
	// Bob tells his friends he relays now; they try again at once.
	b.m.SetRelay(true)
	waitFor(t, "relayed", 15*time.Second, func() bool { return online(a, c) })
	if v := a.state(c).Via; v != "relayed" {
		t.Fatalf("via %q", v)
	}
}

func TestRelayUpgrade(t *testing.T) {
	a, _, c, blk := relayTrio(t, true, 0)
	waitFor(t, "relayed", 30*time.Second, func() bool { return online(a, c) })
	// Over the relayed session they learned each other's addresses; once
	// a direct dial works, the next attempt replaces the relay.
	// (Wake Alice until her loop is waiting on the relayed session, rather
	// than sleeping between attempts, and tries.)
	blk.clear()
	waitFor(t, "direct", 20*time.Second, func() bool {
		a.m.mu.Lock()
		select {
		case a.m.friends[c.id.ID].wake <- struct{}{}:
		default:
		}
		a.m.mu.Unlock()
		sa, sc := a.state(c), c.state(a)
		return sa.State == Online && sc.State == Online && sa.Via != "relayed" && sc.Via != "relayed"
	})
	connected(t, a, c) // both may have dialed directly
	echo(t, a, c, 64<<10)
}

func TestRelayRefused(t *testing.T) {
	blk := &dialBlock{}
	a := newNodeWith(t, "Alice", false, blk.opt)
	c := newNodeWith(t, "Carol", false, blk.opt)
	b := newNodeWith(t, "Bob", false, func(o *Options) { o.Relay = true })
	blk.block(a, c)
	// Bob knows Alice only: he can't relay to Carol.
	a.add(b)
	b.add(a)
	waitFor(t, "Alice online with Bob", 10*time.Second, func() bool { return online(a, b) })
	a.addNoAddr(c)
	c.addNoAddr(a)
	waitFor(t, "relay tried", 30*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		f := a.m.friends[c.id.ID]
		return f.relayTried && f.relayHelpers == 1 && !f.relayFound
	})
	if online(a, c) {
		t.Fatal("connected through a relay that doesn't know Carol")
	}
	if n := len(b.m.RelayStatus().Circuits); n != 0 {
		t.Fatalf("%d circuits", n)
	}
}

// A friend may not use a relay to reach someone who doesn't know them,
// and Carol accepts a relayed connection only from the friend the offer
// names.
func TestRelayStranger(t *testing.T) {
	blk := &dialBlock{}
	a := newNodeWith(t, "Alice", false, blk.opt)
	c := newNodeWith(t, "Carol", true, blk.opt) // accepts friend requests, but not by relay
	// Bob doesn't pass requests on either (that's TestForwardedRequest):
	// this is about the relay.
	b := newNodeWith(t, "Bob", false, func(o *Options) { o.Relay, o.Introductions = true, false })
	blk.block(a, c)
	a.add(b)
	b.add(a)
	b.add(c)
	c.add(b)
	connected(t, a, b)
	connected(t, b, c)
	a.addNoAddr(c) // Carol hasn't added Alice
	waitFor(t, "relay tried", 30*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		f := a.m.friends[c.id.ID]
		return f.relayTried && !f.relayFound
	})
	if online(a, c) || len(c.requests()) != 0 {
		t.Fatal("a relay let a stranger in")
	}
}

func TestRelayLimit(t *testing.T) {
	const limit = 128 << 10
	a, b, c, _ := relayTrio(t, true, limit)
	waitFor(t, "relayed", 30*time.Second, func() bool { return online(a, c) })
	connected(t, a, c) // both tried the relay: let the duplicate settle
	start := time.Now()
	echo(t, a, c, 192<<10) // 384 KiB through Bob, both ways together
	// Less the burst, at least about 2.5 s at the cap.
	if d := time.Since(start); d < 2*time.Second {
		t.Fatalf("took only %v at %d B/s", d, limit)
	}
	if st := b.m.RelayStatus(); st.Limit != limit {
		t.Fatalf("limit %d", st.Limit)
	}
}

func TestPreferDirect(t *testing.T) {
	var lo, hi identity.PeerID
	hi[0] = 1
	m := &Manager{opts: Options{Identity: &identity.Identity{ID: lo}}}
	direct := &session{m: m, peer: hi, outgoing: false}                 // dialed by hi
	relayed := &session{m: m, peer: hi, outgoing: false, relayedBy: hi} // also dialed by hi
	relayedLo := &session{m: m, peer: hi, outgoing: true, relayedBy: hi}
	if preferNew(relayed, direct) || !preferNew(direct, relayed) {
		t.Fatal("direct must beat relayed")
	}
	if !preferNew(relayed, relayedLo) || preferNew(relayedLo, relayed) {
		t.Fatal("between relayed connections the higher dialer wins")
	}
}
