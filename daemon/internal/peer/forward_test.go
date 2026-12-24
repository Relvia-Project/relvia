// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"fmt"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// forwardTrio starts Alice and Carol, who can't dial each other, and Bob,
// friends with both. Alice has added Carol; Carol hasn't added Alice.
func forwardTrio(t *testing.T, carolAccepts bool, bob func(*Options), bobAddsCarol bool) (a, b, c *node) {
	t.Helper()
	blk := &dialBlock{}
	a = newNodeWith(t, "Alice", false, blk.opt)
	c = newNodeWith(t, "Carol", carolAccepts, blk.opt)
	b = newNodeWith(t, "Bob", false, bob)
	blk.block(a, c)
	a.add(b)
	b.add(a)
	connected(t, a, b)
	if bobAddsCarol {
		b.add(c)
		c.add(b)
		connected(t, b, c)
	}
	a.addNoAddr(c)
	return a, b, c
}

// forwardTried waits until Alice has asked her friends to pass her request
// to Carol on, and that attempt has finished.
func forwardTried(t *testing.T, a, c *node) {
	t.Helper()
	waitFor(t, "request passed on, or not", 30*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		f := a.m.friends[c.id.ID]
		return !f.forwardAt.IsZero() && !f.dialing
	})
}

func TestForwardedRequest(t *testing.T) {
	// Bob relays, so Alice and Carol can connect once they're friends.
	a, b, c := forwardTrio(t, true, func(o *Options) { o.Relay = true }, true)
	waitFor(t, "request at Carol", 30*time.Second, func() bool {
		r := c.requests()
		return len(r) == 1 && r[0].ID == a.id.ID
	})
	r := c.requests()[0]
	if r.Via != b.id.ID || r.Name != "Alice" || r.LastAddr != "" || len(r.Addresses) == 0 {
		t.Fatalf("request %+v", r)
	}
	waitFor(t, "Alice sees the request sent", 10*time.Second, func() bool {
		st := a.state(c)
		return st.RequestSent && st.RequestVia == b.id.ID
	})
	if st := a.state(c); st.LastError != "" || st.Unreachable != "" {
		t.Fatalf("Alice's status %+v", st)
	}

	// Once Carol accepts, they're friends and Bob can relay them.
	if _, err := c.m.AcceptRequest(context.Background(), a.id.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Alice and Carol online", 45*time.Second, func() bool { return online(a, c) })
	if st := a.state(c); st.RequestSent || st.RequestVia != (identity.PeerID{}) {
		t.Fatalf("still marked as a sent request: %+v", st)
	}
}

func TestForwardRefused(t *testing.T) {
	for _, tc := range []struct {
		name         string
		carolAccepts bool
		bob          func(*Options)
		bobAddsCarol bool
	}{
		{"Carol takes no requests", false, nil, true},
		{"Bob doesn't know Carol", true, nil, false},
		{"Bob has introductions off", true, func(o *Options) { o.Introductions = false }, true},
		{"Bob's version can't", true, func(o *Options) { o.withoutFeatures = []string{FeatureRequest} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, c := forwardTrio(t, tc.carolAccepts, tc.bob, tc.bobAddsCarol)
			forwardTried(t, a, c)
			if st := a.state(c); st.RequestSent || st.LastError == "" {
				t.Fatalf("Alice's status %+v", st)
			}
			if r := c.requests(); len(r) != 0 {
				t.Fatalf("Carol has requests %+v", r)
			}
		})
	}
}

func TestForwardable(t *testing.T) {
	a, _ := identity.Generate()
	c, _ := identity.Generate()
	m, _ := identity.Generate()
	sign := func(by *identity.Identity, target identity.PeerID) *pb.SignedRequest {
		sr, err := by.SignRequest("x", nil, target, "", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return sr
	}
	if target, ok := forwardable(&pb.RequestForward{Target: c.ID[:], Request: sign(a, c.ID)}, a.ID); !ok || target != c.ID {
		t.Fatal("Alice's own request refused")
	}
	for name, msg := range map[string]*pb.RequestForward{
		// Alice would bring along someone Bob doesn't know.
		"someone else's request": {Target: c.ID[:], Request: sign(m, c.ID)},
		"for another target":     {Target: c.ID[:], Request: sign(a, m.ID)},
		"no request":             {Target: c.ID[:]},
		"bad target":             {Target: []byte{1}, Request: sign(a, c.ID)},
	} {
		if _, ok := forwardable(msg, a.ID); ok {
			t.Errorf("%s: passed on", name)
		}
	}
}

func TestForwardedRefusal(t *testing.T) {
	c := newNode(t, "Carol", true)
	a, _ := identity.Generate()
	b, _ := identity.Generate()
	now := time.Now()
	req := func(by *identity.Identity, target identity.PeerID, at time.Time) *identity.SignedRequest {
		raw, err := by.SignRequest("Alice", nil, target, "", at)
		if err != nil {
			t.Fatal(err)
		}
		sr, err := identity.ParseSignedRequest(raw)
		if err != nil {
			t.Fatal(err)
		}
		return sr
	}
	if reason := c.m.forwardedRefusal(req(a, c.id.ID, now), b.ID, now); reason != "" {
		t.Fatalf("refused: %s", reason)
	}
	for name, sr := range map[string]*identity.SignedRequest{
		"for someone else":      req(a, b.ID, now),
		"from Bob himself":      req(b, c.id.ID, now),
		"from Carol herself":    req(c.id, c.id.ID, now),
		"too old":               req(a, c.id.ID, now.Add(-requestFresh-time.Minute)),
		"too far in the future": req(a, c.id.ID, now.Add(requestFresh+time.Minute)),
	} {
		if reason := c.m.forwardedRefusal(sr, b.ID, now); reason == "" {
			t.Errorf("%s: accepted", name)
		}
	}

	// Rejecting a request refuses replays of it, but not a new one.
	if err := c.db.PutFriendRequest(context.Background(), store.FriendRequest{
		ID: a.ID, PublicKey: a.Public, Name: "Alice", ReceivedAt: now, Via: b.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.m.RejectRequest(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	if reason := c.m.forwardedRefusal(req(a, c.id.ID, now.Add(-time.Minute)), b.ID, now); reason == "" {
		t.Error("replay of a rejected request accepted")
	}
	later := now.Add(2 * time.Second)
	if reason := c.m.forwardedRefusal(req(a, c.id.ID, later), b.ID, later); reason != "" {
		t.Errorf("new request after a rejection refused: %s", reason)
	}

	c.m.SetAcceptRequests(false)
	if reason := c.m.forwardedRefusal(req(a, c.id.ID, later), b.ID, later); reason == "" {
		t.Error("accepted with requests off")
	}
}

func TestAdmitRequestPerVia(t *testing.T) {
	via, _ := identity.Generate()
	other, _ := identity.Generate()
	var pending []store.FriendRequest
	for i := range maxRequestsPerVia {
		r := fakeRequest(t, fmt.Sprintf("192.168.1.%d:1", i+1), time.Hour)
		r.Via = via.ID
		pending = append(pending, r)
	}
	if _, refusal := admitRequest(pending, store.FriendRequest{Via: via.ID}); refusal == "" {
		t.Error("one request too many through one friend admitted")
	}
	if _, refusal := admitRequest(pending, store.FriendRequest{Via: other.ID}); refusal != "" {
		t.Errorf("request through another friend refused: %s", refusal)
	}
	if _, refusal := admitRequest(pending, store.FriendRequest{LastAddr: "203.0.113.1:9"}); refusal != "" {
		t.Errorf("direct request refused: %s", refusal)
	}
}
