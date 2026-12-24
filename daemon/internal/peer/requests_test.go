// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

func TestRequestNet(t *testing.T) {
	for _, c := range []struct {
		addr, want string
	}{
		{"203.0.113.77:47530", "203.0.113.0/24"},
		{"[2001:db8:1:2:3:4:5:6]:47530", "2001:db8:1:2::/64"},
		{"[::ffff:203.0.113.77]:1", "203.0.113.0/24"},
		{"127.0.0.1:47530", ""},
		{"192.168.1.20:47530", ""},
		{"10.0.0.5:47530", ""},
		{"[fe80::1]:47530", ""},
		{"[fd00::1]:47530", ""},
		{"", ""},
		{"not an address", ""},
	} {
		p, ok := requestNet(c.addr)
		got := ""
		if ok {
			got = p.String()
		}
		if got != c.want {
			t.Errorf("requestNet(%q) = %q, want %q", c.addr, got, c.want)
		}
	}
}

// fakeRequest is a pending request from addr, received age ago.
func fakeRequest(tb testing.TB, addr string, age time.Duration) store.FriendRequest {
	tb.Helper()
	id, err := identity.Generate()
	if err != nil {
		tb.Fatal(err)
	}
	return store.FriendRequest{ID: id.ID, PublicKey: id.Public, Name: "Stranger", LastAddr: addr,
		ReceivedAt: time.Now().UTC().Add(-age).Truncate(time.Second)}
}

// publicAddr is a different /24 for every i.
func publicAddr(i int) string {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{198, byte(18 + i/256), byte(i % 256), 9}), 47530).String()
}

func TestAdmitRequest(t *testing.T) {
	var pending []store.FriendRequest
	for i := range maxRequestsPerNet {
		pending = append(pending, fakeRequest(t, fmt.Sprintf("203.0.113.%d:1", i+1), time.Hour))
	}
	if _, refusal := admitRequest(pending, store.FriendRequest{LastAddr: "203.0.113.200:9"}); refusal == "" {
		t.Error("a fourth request from one /24 was admitted")
	}
	for _, addr := range []string{"203.0.114.1:9", "192.168.1.2:9", "127.0.0.1:9"} {
		if evict, refusal := admitRequest(pending, store.FriendRequest{LastAddr: addr}); refusal != "" || evict != nil {
			t.Errorf("%s: evict %v, refusal %q", addr, evict, refusal)
		}
	}
	// Local addresses have no limit.
	var local []store.FriendRequest
	for i := range 10 {
		local = append(local, fakeRequest(t, fmt.Sprintf("192.168.1.%d:1", i+1), time.Hour))
	}
	if _, refusal := admitRequest(local, store.FriendRequest{LastAddr: "192.168.1.200:9"}); refusal != "" {
		t.Errorf("LAN request refused: %s", refusal)
	}

	// A full list makes room by dropping the request waiting longest
	// without a refresh.
	var full []store.FriendRequest
	for i := range maxPendingRequests {
		full = append(full, fakeRequest(t, publicAddr(i), time.Duration(i%37+1)*time.Hour))
	}
	full[42].ReceivedAt = time.Now().Add(-30 * 24 * time.Hour)
	evict, refusal := admitRequest(full, store.FriendRequest{LastAddr: "203.0.114.1:9"})
	if refusal != "" || evict == nil || evict.ID != full[42].ID {
		t.Fatalf("full list: evict %v, refusal %q; want request 42", evict, refusal)
	}
	// ... unless the network limit refuses the new one first.
	if evict, refusal := admitRequest(full, store.FriendRequest{LastAddr: publicAddr(7)}); refusal != "" || evict == nil {
		t.Fatalf("one from a known /24: evict %v, refusal %q", evict, refusal)
	}
	full = append(full[:maxPendingRequests-3], pending...)
	if evict, refusal := admitRequest(full, store.FriendRequest{LastAddr: "203.0.113.200:9"}); refusal == "" || evict != nil {
		t.Fatalf("full list, /24 at its limit: evict %v, refusal %q", evict, refusal)
	}
}

func (n *node) putRequests(reqs ...store.FriendRequest) {
	n.t.Helper()
	for _, r := range reqs {
		if err := n.db.PutFriendRequest(context.Background(), r); err != nil {
			n.t.Fatal(err)
		}
	}
}

func requestIDs(reqs []store.FriendRequest) []identity.PeerID {
	var ids []identity.PeerID
	for _, r := range reqs {
		ids = append(ids, r.ID)
	}
	return ids
}

// A full list no longer drops new requests: the one waiting longest goes.
func TestRequestListFull(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", true)
	var spam []store.FriendRequest
	for i := range maxPendingRequests {
		spam = append(spam, fakeRequest(t, publicAddr(i), time.Duration(i+1)*time.Hour))
	}
	b.putRequests(spam...)

	a.add(b)
	waitFor(t, "Alice's request at Bob", 10*time.Second, func() bool {
		return slices.Contains(requestIDs(b.requests()), a.id.ID)
	})
	ids := requestIDs(b.requests())
	if len(ids) != maxPendingRequests || slices.Contains(ids, spam[len(spam)-1].ID) {
		t.Fatalf("%d requests; oldest still there: %v", len(ids), slices.Contains(ids, spam[len(spam)-1].ID))
	}
}

// Requests not refreshed for requestExpiry go, also while none arrive.
func TestRequestsExpire(t *testing.T) {
	b := newNode(t, "Bob", true)
	old := fakeRequest(t, publicAddr(1), requestExpiry+time.Hour)
	recent := fakeRequest(t, publicAddr(2), requestExpiry-time.Hour)
	b.putRequests(old, recent)
	b.stop()
	b.start("Bob", true) // the sweep runs at start, then every requestSweep
	waitFor(t, "expiry", 5*time.Second, func() bool { return len(b.requests()) == 1 })
	if got := b.requests()[0].ID; got != recent.ID {
		t.Fatalf("kept %s, want the recent one", got)
	}
}

func TestRejectAllRequests(t *testing.T) {
	b := newNode(t, "Bob", true)
	b.putRequests(fakeRequest(t, publicAddr(1), time.Hour), fakeRequest(t, publicAddr(2), time.Minute))
	n, err := b.m.RejectAllRequests(context.Background())
	if err != nil || n != 2 || len(b.requests()) != 0 {
		t.Fatalf("rejected %d, %v; %d left", n, err, len(b.requests()))
	}
	waitFor(t, "event", 5*time.Second, func() bool {
		for {
			select {
			case ev := <-b.events:
				if ev.Kind == RequestsChanged {
					return true
				}
			default:
				return false
			}
		}
	})
}

// A request isn't saved for a key that became a friend or was blocked after
// its connection was let in.
func TestNoRequestFromFriendOrBlocked(t *testing.T) {
	b := newNode(t, "Bob", true)
	ids := b.addStrangers(t, 2)
	if err := b.m.Block(context.Background(), ids[1]); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		r := fakeRequest(t, publicAddr(1), 0)
		r.ID = id
		if saved, _, err := b.m.saveRequest(context.Background(), r); saved || err != nil {
			t.Errorf("saved %v, %v", saved, err)
		}
	}
	if n := len(b.requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

// Someone whose request was rejected keeps trying: that doesn't bring it
// back, tells them nothing, and is over once we add them ourselves.
func TestRejectedStaysAway(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", true)
	ctx := context.Background()
	a.add(b)
	waitFor(t, "Alice's request at Bob", 10*time.Second, func() bool { return len(b.requests()) == 1 })
	waitFor(t, "Alice sees it sent", 10*time.Second, func() bool { return a.state(b).RequestSent })
	if err := b.m.RejectRequest(ctx, a.id.ID); err != nil {
		t.Fatal(err)
	}
	a.m.mu.Lock()
	f := a.m.friends[b.id.ID]
	a.m.mu.Unlock()
	if err := a.m.dialFriend(ctx, f); !errors.Is(err, errRequestRecorded) {
		t.Fatalf("Alice's retry: %v", err)
	}
	if r := b.requests(); len(r) != 0 {
		t.Fatalf("back after the retry: %+v", r)
	}

	// The same through a friend, and with every request rejected at once.
	c, _ := identity.Generate()
	r := store.FriendRequest{ID: c.ID, PublicKey: c.Public, ReceivedAt: time.Now(), Via: newPeerID(t).ID}
	b.putRequests(r)
	if n, err := b.m.RejectAllRequests(ctx); err != nil || n != 1 {
		t.Fatalf("rejected %d, %v", n, err)
	}
	if saved, _, err := b.m.saveRequest(ctx, r); saved || !errors.Is(err, errRequestRejected) {
		t.Fatalf("saved %v, %v", saved, err)
	}
	// After a while they can ask again.
	r.ReceivedAt = time.Now().Add(rejectedFor + time.Minute)
	if saved, _, err := b.m.saveRequest(ctx, r); !saved || err != nil {
		t.Fatalf("a week later: saved %v, %v", saved, err)
	}

	b.add(a)
	waitFor(t, "Alice and Bob online", 15*time.Second, func() bool { return online(a, b) })
}
