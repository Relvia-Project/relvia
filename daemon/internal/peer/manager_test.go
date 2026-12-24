// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// node is one in-process peer for tests.
type node struct {
	t      testing.TB
	dir    string
	id     *identity.Identity
	db     *store.Store
	m      *Manager
	events chan Event
	listen string
	extra  func(*Options) // extra options for start
}

func testLog() *slog.Logger {
	if os.Getenv("RELVIA_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newNode(t testing.TB, name string, acceptRequests bool) *node {
	return newNodeWith(t, name, acceptRequests, nil)
}

func newNodeWith(t testing.TB, name string, acceptRequests bool, extra func(*Options)) *node {
	t.Helper()
	dir := t.TempDir()
	id, err := identity.LoadOrCreate(filepath.Join(dir, "identity-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	n := &node{t: t, dir: dir, id: id, listen: "127.0.0.1:0", extra: extra}
	n.start(name, acceptRequests)
	return n
}

func (n *node) start(name string, acceptRequests bool) {
	t := n.t
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(n.dir, "relvia.db"))
	if err != nil {
		t.Fatal(err)
	}
	n.db = db
	n.events = make(chan Event, 1024)
	events := n.events
	opts := Options{
		Log:            testLog().With("node", name),
		Identity:       n.id,
		Store:          db,
		Listen:         n.listen,
		Name:           name,
		AcceptRequests: acceptRequests,
		Introductions:  true,
		OnEvent: func(ev Event) {
			select {
			case events <- ev:
			default:
			}
		},
	}
	if n.extra != nil {
		n.extra(&opts)
	}
	n.m = New(opts)
	if err := n.m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := n.m.ListenError(); err != nil {
		t.Fatal(err)
	}
	// Restarts reuse the port, so friends' saved addresses stay valid.
	n.listen = n.m.ListenAddress()
	t.Cleanup(n.stop)
}

func (n *node) stop() {
	if n.m != nil {
		n.m.Stop()
		n.db.Close()
		n.m = nil
	}
}

func (n *node) code() *identity.FriendCode {
	n.t.Helper()
	s, err := n.m.FriendCode()
	if err != nil {
		n.t.Fatal(err)
	}
	fc, err := identity.ParseFriendCode(s)
	if err != nil {
		n.t.Fatal(err)
	}
	return fc
}

func (n *node) add(other *node) {
	n.t.Helper()
	if _, err := n.m.AddFriend(context.Background(), other.code(), ""); err != nil {
		n.t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (n *node) state(of *node) FriendStatus {
	st, _ := n.m.Friend(of.id.ID)
	return st
}

// connected waits until a and b share one settled session. "Online" on
// both sides isn't enough when both dialed: each side can briefly hold a
// different connection, and whatever is opened on the one that loses the
// duplicate race is closed with it. Settled means both sessions are the
// same live connection, neither side is still dialing, and that holds for
// a few polls (a dial loop may be about to start). Relayed connections
// all show the relay's address, so the dialer tells them apart.
func connected(t *testing.T, a, b *node) {
	t.Helper()
	settled := func() bool {
		sa, dialingA := a.session(b)
		sb, dialingB := b.session(a)
		return sa != nil && sb != nil && !dialingA && !dialingB &&
			sa.conn.Context().Err() == nil && sb.conn.Context().Err() == nil &&
			sa.dialer() == sb.dialer() &&
			sa.conn.LocalAddr().String() == sb.conn.RemoteAddr().String() &&
			sa.conn.RemoteAddr().String() == sb.conn.LocalAddr().String()
	}
	stable := 0
	waitFor(t, a.m.opts.Name+" and "+b.m.opts.Name+" on one connection", 10*time.Second, func() bool {
		if !settled() {
			stable = 0
			return false
		}
		stable++
		return stable >= 10 // 200 ms
	})
}

// session returns n's session with a friend and whether n is dialing them.
func (n *node) session(of *node) (*session, bool) {
	n.m.mu.Lock()
	defer n.m.mu.Unlock()
	f := n.m.friends[of.id.ID]
	if f == nil {
		return nil, false
	}
	return f.sess, f.dialing
}

func (n *node) requests() []store.FriendRequest {
	r, err := n.db.FriendRequests(context.Background())
	if err != nil {
		n.t.Fatal(err)
	}
	return r
}

func TestMutualAddConnects(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNode(t, "Bob", false)
	a.add(b)
	b.add(a)
	waitFor(t, "both online", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
	waitFor(t, "latency measured", 5*time.Second, func() bool {
		return a.state(b).RTT > 0 && b.state(a).RTT > 0
	})
	if got := a.state(b).Name; got != "Bob" {
		t.Errorf("Alice sees name %q", got)
	}
	// Names learned from Hello are saved, as is the address.
	f, err := b.db.Friend(context.Background(), a.id.ID)
	if err != nil || f.Name != "Alice" || f.LastAddr == "" || f.LastSeenAt.IsZero() {
		t.Errorf("stored friend %+v, %v", f, err)
	}

	// A new display name reaches the friend.
	a.m.SetName("Alice Liddell")
	waitFor(t, "name update", 5*time.Second, func() bool { return b.state(a).Name == "Alice Liddell" })
}

func TestFriendRequestFlow(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", true)
	a.add(b) // one-way: Bob doesn't know Alice yet

	waitFor(t, "request at Bob", 10*time.Second, func() bool { return len(b.requests()) == 1 })
	r := b.requests()[0]
	if r.ID != a.id.ID || r.Name != "Alice" || len(r.Addresses) == 0 {
		t.Fatalf("request %+v", r)
	}
	waitFor(t, "Alice sees request sent", 5*time.Second, func() bool { return a.state(b).RequestSent })
	if st := a.state(b).State; st == Online {
		t.Fatal("online before acceptance")
	}

	if _, err := b.m.AcceptRequest(context.Background(), a.id.ID); err != nil {
		t.Fatal(err)
	}
	if len(b.requests()) != 0 {
		t.Fatal("request not cleared on accept")
	}
	waitFor(t, "both online after accept", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
	if a.state(b).RequestSent {
		t.Fatal("RequestSent still set when online")
	}
}

func TestRequestsOffRefuses(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", false)
	a.add(b)
	waitFor(t, "dial error", 10*time.Second, func() bool { return a.state(b).LastError != "" })
	if len(b.requests()) != 0 {
		t.Fatal("request stored while requests are off")
	}
	if st := a.state(b); st.State == Online || st.RequestSent {
		t.Fatalf("state %+v", st)
	}
	// Bob adding Alice later connects (Bob dials at once).
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool { return a.state(b).State == Online })
}

// syncBuffer is a bytes.Buffer that goroutines can log to.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The dialer is told it was refused, not that we were unreachable, and the
// refusing side leaves a trace in its debug log.
func TestRequestsOffExplained(t *testing.T) {
	var log syncBuffer
	a := newNode(t, "Alice", true)
	b := newNodeWith(t, "Bob", false, func(o *Options) {
		o.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	a.add(b)
	waitFor(t, "dial error", 10*time.Second, func() bool { return a.state(b).LastError != "" })
	if st := a.state(b); !strings.Contains(st.LastError, errRefused.Error()) {
		t.Fatalf("LastError %q doesn't say they refused", st.LastError)
	}
	waitFor(t, "refusal logged", 5*time.Second, func() bool {
		s := log.String()
		return strings.Contains(s, "refused a stranger's connection") &&
			strings.Contains(s, a.id.ID.Fingerprint()) && strings.Contains(s, "friend requests are off")
	})
}

func TestSummarizeDialErrors(t *testing.T) {
	timeout := errors.New("timeout: no recent network activity")
	at := func(addr string, err error) error { return fmt.Errorf("%s: %w", addr, err) }
	cases := []struct {
		name string
		errs []error
		want string
	}{
		{"one", []error{at("1.2.3.4:5", timeout)}, "1.2.3.4:5: " + timeout.Error()},
		{"request beats all", []error{at("1.2.3.4:5", timeout), at("10.0.0.1:5", errRequestRecorded)}, errRequestRecorded.Error()},
		{"refusal beats timeout", []error{at("10.0.0.1:5", timeout), at("1.2.3.4:5", errRefused)}, "1.2.3.4:5: " + errRefused.Error()},
		{"every reason kept", []error{at("1.2.3.4:5", timeout), at("10.0.0.1:5", timeout)},
			"could not reach any of 2 addresses (1.2.3.4:5: " + timeout.Error() + "; 10.0.0.1:5: " + timeout.Error() + ")"},
	}
	for _, c := range cases {
		if got := summarizeDialErrors(c.errs).Error(); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if err := summarizeDialErrors([]error{at("10.0.0.1:5", timeout), at("1.2.3.4:5", errRefused)}); !errors.Is(err, errRefused) {
		t.Errorf("refusal lost: %v", err)
	}
}

func TestRemoveDropsImmediately(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", false)
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})

	start := time.Now()
	if err := a.m.RemoveFriend(context.Background(), b.id.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.m.Friend(b.id.ID); ok {
		t.Fatal("still listed after remove")
	}
	waitFor(t, "Bob sees Alice offline", 3*time.Second, func() bool { return b.state(a).State != Online })
	if d := time.Since(start); d > time.Second {
		t.Errorf("drop took %v", d)
	}
	// Bob keeps trying; Alice accepts requests, so Bob ends up as one.
	waitFor(t, "Bob's attempt recorded as a request", 15*time.Second, func() bool { return len(a.requests()) == 1 })
	if err := a.m.RemoveFriend(context.Background(), b.id.ID); err != ErrNotFound {
		t.Fatalf("second remove: %v", err)
	}
}

func TestBlock(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", true)
	b.add(a)
	waitFor(t, "request at Alice", 10*time.Second, func() bool { return len(a.requests()) == 1 })
	if err := a.m.Block(context.Background(), b.id.ID); err != nil {
		t.Fatal(err)
	}
	if len(a.requests()) != 0 {
		t.Fatal("request kept after block")
	}
	// Bob retrying is refused at the TLS layer and leaves no request.
	b.m.mu.Lock()
	f := b.m.friends[a.id.ID]
	b.m.mu.Unlock()
	if err := b.m.dialFriend(context.Background(), f); err == nil {
		t.Fatal("blocked peer connected")
	}
	if len(a.requests()) != 0 {
		t.Fatal("blocked peer left a request")
	}
	// Adding them deliberately lifts the block.
	a.add(b)
	if blocked, _ := a.db.IsBlocked(context.Background(), b.id.ID); blocked {
		t.Fatal("still blocked after add")
	}
	waitFor(t, "online", 10*time.Second, func() bool { return a.state(b).State == Online })
}

func TestSimultaneousDialKeepsOneConnection(t *testing.T) {
	for i := range 5 {
		a := newNode(t, "Alice", false)
		b := newNode(t, "Bob", false)
		// Add both before either can dial, so both dial at once.
		codeA, codeB := a.code(), b.code()
		errs := make(chan error, 2)
		a.m.mu.Lock()
		b.m.mu.Lock()
		go func() { _, err := a.m.AddFriend(context.Background(), codeB, ""); errs <- err }()
		go func() { _, err := b.m.AddFriend(context.Background(), codeA, ""); errs <- err }()
		time.Sleep(10 * time.Millisecond)
		b.m.mu.Unlock()
		a.m.mu.Unlock()
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, "online", 10*time.Second, func() bool {
			return a.state(b).State == Online && b.state(a).State == Online
		})
		// Let any duplicate settle, then both must agree on one connection.
		time.Sleep(500 * time.Millisecond)
		a.m.mu.Lock()
		sa := a.m.friends[b.id.ID].sess
		a.m.mu.Unlock()
		b.m.mu.Lock()
		sb := b.m.friends[a.id.ID].sess
		b.m.mu.Unlock()
		if sa == nil || sb == nil {
			t.Fatalf("round %d: session lost after settling", i)
		}
		if sa.dialer() != sb.dialer() {
			t.Fatalf("round %d: sides kept different connections", i)
		}
		if sa.conn.Context().Err() != nil || sb.conn.Context().Err() != nil {
			t.Fatalf("round %d: kept a closed connection", i)
		}
		a.stop()
		b.stop()
	}
}

func TestReconnectAfterRestart(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNode(t, "Bob", false)
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool { return a.state(b).State == Online })

	b.stop()
	waitFor(t, "offline", 5*time.Second, func() bool { return a.state(b).State != Online })
	b.start("Bob", false)
	waitFor(t, "online again", 15*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
}

func TestNextBackoff(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	month := 30 * 24 * time.Hour
	for _, c := range []struct {
		name        string
		seen, added time.Time
		limit       time.Duration
	}{
		{"seen just now", now, ago(month), backoffMax},
		{"seen within a day", ago(longAway - time.Minute), ago(month), backoffMax},
		{"seen a day ago", ago(longAway), ago(month), backoffMaxAway},
		{"never seen, just added", time.Time{}, now, backoffMax},
		{"never seen, added long ago", time.Time{}, ago(month), backoffMaxAway},
		{"clock set back", now.Add(month), ago(month), backoffMax},
	} {
		rec := store.Friend{LastSeenAt: c.seen, AddedAt: c.added}
		// Everyone starts with the same short pauses.
		if got := nextBackoff(backoffMin, rec, now); got != 2*backoffMin {
			t.Errorf("%s: backoff after %v is %v", c.name, backoffMin, got)
		}
		b := backoffMin
		for range 20 {
			b = nextBackoff(b, rec, now)
		}
		if b != c.limit {
			t.Errorf("%s: backoff grows to %v, want %v", c.name, b, c.limit)
		}
	}
}

func TestNextRequestRetry(t *testing.T) {
	var got []time.Duration
	for d := requestRetry; len(got) < 6; d = nextRequestRetry(d) {
		got = append(got, d/time.Minute)
	}
	if want := []time.Duration{1, 2, 4, 8, 15, 15}; !slices.Equal(got, want) {
		t.Fatalf("minutes between retries %v, want %v", got, want)
	}
}

func TestAddSelfAndDuplicate(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNode(t, "Bob", false)
	if _, err := a.m.AddFriend(context.Background(), a.code(), ""); err != ErrSelf {
		t.Fatalf("add self: %v", err)
	}
	a.add(b)
	if _, err := a.m.AddFriend(context.Background(), b.code(), ""); err != ErrExists {
		t.Fatalf("add twice: %v", err)
	}
}

func TestAdvertisedAddresses(t *testing.T) {
	ap := func(s string) net.Addr {
		u, err := net.ResolveUDPAddr("udp", s)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	got := advertisedAddresses(ap("127.0.0.1:4000").(*net.UDPAddr).AddrPort(), []string{"my.ddns.net:4000", "bad"}, nil, nil)
	if len(got) != 2 || got[0] != "my.ddns.net:4000" || got[1] != "127.0.0.1:4000" {
		t.Fatalf("specific listen: %v", got)
	}
	got = advertisedAddresses(ap("0.0.0.0:4000").(*net.UDPAddr).AddrPort(), nil, []string{"203.0.113.5:4100"},
		[]localAddr{{ip: ip("2001:db8::7")}, {ip: ip("10.0.0.2")}, {ip: ip("192.0.2.9")}, {ip: ip("fe80::1")}})
	if want := []string{"203.0.113.5:4100", "10.0.0.2:4000", "192.0.2.9:4000"}; !slices.Equal(got, want) {
		t.Fatalf("all interfaces: %v, want %v", got, want)
	}
	for _, a := range advertisedAddresses(ap("0.0.0.0:4000").(*net.UDPAddr).AddrPort(), nil, nil, interfaceAddrs()) {
		if _, err := identity.ParseAddress(a); err != nil {
			t.Errorf("unparseable address %q", a)
		}
	}
	mapped := &net.UDPAddr{IP: net.ParseIP("::ffff:192.0.2.7"), Port: 47530}
	if got := addrString(mapped); got != "192.0.2.7:47530" {
		t.Fatalf("addrString = %q", got)
	}
	if got := dialTargets("", "1.2.3.4:5", []string{"1.2.3.4:5", "x.example:5", "junk"}); len(got) != 2 {
		t.Fatalf("dialTargets: %v", got)
	}
}

func TestHelloVersion(t *testing.T) {
	a := newNodeWith(t, "Alice", false, func(o *Options) { o.Version = "1.2.3" })
	b := newNodeWith(t, "Bob", false, func(o *Options) { o.Version = "2.0.0\n\x1b[31mrc1" })
	a.add(b)
	b.add(a)
	waitFor(t, "both online", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
	if got := b.state(a).Version; got != "1.2.3" {
		t.Errorf("Bob sees version %q", got)
	}
	if got := a.state(b).Version; got != "2.0.0[31mrc1" {
		t.Errorf("Alice sees version %q", got)
	}
	b.stop()
	waitFor(t, "offline", 10*time.Second, func() bool { return a.state(b).State != Online })
	if got := a.state(b).Version; got != "" {
		t.Errorf("version %q while offline", got)
	}
}

// TestNewerProtocolRefused checks that a friend speaking a newer protocol
// is refused, and that both sides say why.
func TestNewerProtocolRefused(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNodeWith(t, "Bob", false, func(o *Options) { o.protocolVersion = ProtocolVersion + 1 })
	a.add(b)
	b.add(a)
	waitFor(t, "Alice's error", 10*time.Second, func() bool {
		st := a.state(b)
		return st.State != Online && strings.Contains(st.LastError, "newer Relvia")
	})
	if st := a.state(b); st.Unreachable != "" {
		t.Errorf("Alice explains reachability: %q", st.Unreachable)
	}
	waitFor(t, "Bob's error", 10*time.Second, func() bool {
		st := b.state(a)
		return st.State != Online && st.LastError == errOlderPeer.Error()
	})
}
