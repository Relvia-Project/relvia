// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// suggestTrio starts Bob, friends with Alice and Carol, who don't know each
// other and can't dial each other.
func suggestTrio(t *testing.T, alice, bob, carol func(*Options)) (a, b, c *node) {
	t.Helper()
	blk := &dialBlock{}
	with := func(f func(*Options)) func(*Options) {
		return func(o *Options) {
			blk.opt(o)
			if f != nil {
				f(o)
			}
		}
	}
	a = newNodeWith(t, "Alice", true, with(alice))
	c = newNodeWith(t, "Carol", true, with(carol))
	b = newNodeWith(t, "Bob", true, func(o *Options) {
		o.Relay = true
		if bob != nil {
			bob(o)
		}
	})
	blk.block(a, c)
	for _, n := range []*node{a, c} {
		n.add(b)
		b.add(n)
		connected(t, n, b)
	}
	return a, b, c
}

func (n *node) introduce(friend *node, note string, to ...*node) (bool, error) {
	var ids []identity.PeerID
	for _, x := range to {
		ids = append(ids, x.id.ID)
	}
	return n.m.Introduce(context.Background(), friend.id.ID, ids, note)
}

func (n *node) suggestions() []store.Suggestion {
	n.t.Helper()
	l, err := n.db.Suggestions(context.Background())
	if err != nil {
		n.t.Fatal(err)
	}
	return l
}

func (n *node) agree(message string, to ...*node) {
	n.t.Helper()
	var ids []identity.PeerID
	for _, x := range to {
		ids = append(ids, x.id.ID)
	}
	if got, err := n.m.AcceptSuggestions(context.Background(), ids, message); err != nil || got != len(ids) {
		n.t.Fatalf("added %d, %v", got, err)
	}
}

func TestIntroduceFriends(t *testing.T) {
	a, b, c := suggestTrio(t, nil, nil, nil)
	if err := b.m.RenameFriend(context.Background(), c.id.ID, "Annoying Carol"); err != nil {
		t.Fatal(err)
	}
	if delivered, err := b.introduce(a, "You both climb", c); err != nil || !delivered {
		t.Fatalf("delivered %v, %v", delivered, err)
	}
	l := a.suggestions()
	// The name Carol chose, not Bob's nickname for her.
	if len(l) != 1 || l[0].ID != c.id.ID || l[0].By != b.id.ID || l[0].Name != "Carol" || l[0].Note != "You both climb" {
		t.Fatalf("suggestions %+v", l)
	}
	// Carol hears nothing until Alice agrees.
	time.Sleep(300 * time.Millisecond)
	if r := c.requests(); len(r) != 0 || a.m.IsFriend(c.id.ID) {
		t.Fatalf("too early: %+v", r)
	}

	a.agree("Hi, it's Alice", c)
	if l := a.suggestions(); len(l) != 0 {
		t.Fatalf("still suggested: %+v", l)
	}
	if st := a.state(c); len(st.Addresses) != 0 {
		t.Fatalf("Alice has Carol's addresses: %v", st.Addresses)
	}
	waitFor(t, "request at Carol", 15*time.Second, func() bool { return len(c.requests()) == 1 })
	r := c.requests()[0]
	if r.ID != a.id.ID || r.Via != b.id.ID || !r.Introduced || r.Note != "You both climb" || r.Message != "Hi, it's Alice" {
		t.Fatalf("request %+v", r)
	}
	if _, err := c.m.AcceptRequest(context.Background(), a.id.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Alice and Carol online", 45*time.Second, func() bool { return online(a, c) })
	if a.state(c).SuggestedBy != b.id.ID || c.state(a).SuggestedBy != b.id.ID {
		t.Fatal("who introduced them isn't recorded")
	}
}

// A request Alice makes by herself isn't marked as an introduction.
func TestForwardedNotIntroduced(t *testing.T) {
	a, _, c := suggestTrio(t, nil, nil, nil)
	a.addNoAddr(c)
	waitFor(t, "request at Carol", 15*time.Second, func() bool { return len(c.requests()) == 1 })
	if r := c.requests()[0]; r.Introduced || r.Note != "" {
		t.Fatalf("request %+v", r)
	}
}

func TestIntroduceOffline(t *testing.T) {
	a, b, c := suggestTrio(t, nil, nil, nil)
	a.stop()
	waitFor(t, "Alice offline", 10*time.Second, func() bool { return b.m.session(a.id.ID) == nil })
	if delivered, err := b.introduce(a, "", c); err != nil || delivered {
		t.Fatalf("delivered %v, %v", delivered, err)
	}
	a.start("Alice", true)
	waitFor(t, "suggestion at Alice", 20*time.Second, func() bool { return len(a.suggestions()) == 1 })
	waitFor(t, "marked as sent", 10*time.Second, func() bool {
		l, err := b.db.UnsentIntroductions(context.Background(), a.id.ID)
		return err == nil && len(l) == 0
	})
}

// Both were introduced to each other and agreed: no request is needed.
func TestIntroduceBothWays(t *testing.T) {
	a, b, c := suggestTrio(t, nil, nil, nil)
	for _, p := range [][2]*node{{a, c}, {c, a}} {
		if delivered, err := b.introduce(p[0], "", p[1]); err != nil || !delivered {
			t.Fatalf("delivered %v, %v", delivered, err)
		}
	}
	a.agree("", c)
	c.agree("", a)
	waitFor(t, "Alice and Carol online", 60*time.Second, func() bool { return online(a, c) })
}

// Carol's version knows only requests passed on.
func TestIntroduceToOlderVersion(t *testing.T) {
	a, b, c := suggestTrio(t, nil, nil, func(o *Options) { o.withoutFeatures = []string{FeatureSuggest} })
	if delivered, err := b.introduce(a, "", c); err != nil || !delivered {
		t.Fatalf("delivered %v, %v", delivered, err)
	}
	a.agree("", c)
	waitFor(t, "request at Carol", 15*time.Second, func() bool { return len(c.requests()) == 1 })
}

func TestIntroduceRefused(t *testing.T) {
	check := func(t *testing.T, a, b, c *node, want error) {
		t.Helper()
		if delivered, err := b.introduce(a, "", c); delivered || !errors.Is(err, want) {
			t.Errorf("delivered %v, %v; want %v", delivered, err, want)
		}
		if _, err := b.db.Introduction(context.Background(), a.id.ID, c.id.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("introduction kept: %v", err)
		}
		if l := a.suggestions(); len(l) != 0 {
			t.Errorf("suggestions %+v", l)
		}
	}
	t.Run("old Alice", func(t *testing.T) {
		a, b, c := suggestTrio(t, func(o *Options) { o.withoutFeatures = []string{FeatureSuggest} }, nil, nil)
		check(t, a, b, c, ErrSuggestVersion)
	})
	t.Run("introductions off", func(t *testing.T) {
		a, b, c := suggestTrio(t, nil, func(o *Options) { o.Introductions = false }, nil)
		check(t, a, b, c, ErrIntroductionsOff)
	})
	t.Run("others", func(t *testing.T) {
		a, b, c := suggestTrio(t, nil, nil, nil)
		check(t, a, b, a, ErrBadIntroduction)
		stranger := newNode(t, "Dave", true)
		check(t, a, b, stranger, ErrNotFound)
		b.addNoAddr(stranger)
		check(t, a, b, stranger, ErrNeverConnected)
		check(t, stranger, b, c, ErrNeverConnected)
		a.m.SetAcceptRequests(false)
		check(t, a, b, c, ErrNoRequests)
	})
}

// Alice silently leaves out people she knows or blocked, and Bob's daemon
// is told nothing about it.
func TestSuggestionFiltered(t *testing.T) {
	a := newNode(t, "Alice", true)
	b := newNode(t, "Bob", true)
	a.add(b)
	b.add(a)
	connected(t, a, b)
	friend, blocked, fresh := newPeerID(t), newPeerID(t), newPeerID(t)
	ctx := context.Background()
	if _, err := a.m.AddFriend(ctx, &identity.FriendCode{ID: friend.ID, PublicKey: friend.Public}, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.db.PutFriendRequest(ctx, store.FriendRequest{ID: blocked.ID, PublicKey: blocked.Public, ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := a.m.Block(ctx, blocked.ID); err != nil {
		t.Fatal(err)
	}
	msg := &pb.FriendSuggestion{}
	for _, id := range []*identity.Identity{friend, blocked, fresh, a.id} {
		msg.People = append(msg.People, &pb.SuggestedPeer{PublicKey: id.Public, DisplayName: "X"})
	}
	n, err := a.m.saveSuggestions(b.id.ID, parseSuggestion(msg, b.id.ID, time.Now()))
	if err != nil || n != 1 {
		t.Fatalf("saved %d, %v", n, err)
	}
	if l := a.suggestions(); len(l) != 1 || l[0].ID != fresh.ID {
		t.Fatalf("suggestions %+v", l)
	}
	// Someone who isn't a friend (any more) can't suggest anyone.
	if n, err := a.m.saveSuggestions(fresh.ID, parseSuggestion(msg, fresh.ID, time.Now())); err != nil || n != 0 {
		t.Fatalf("saved %d from a stranger, %v", n, err)
	}
	if err := a.m.DismissSuggestions(ctx, []identity.PeerID{fresh.ID}); err != nil {
		t.Fatal(err)
	}
	if l := a.suggestions(); len(l) != 0 {
		t.Fatalf("after dismissing: %+v", l)
	}
}

func newPeerID(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Alice's other friends aren't asked about Carol while Bob can pass the
// request on.
func TestIntroducerAskedFirst(t *testing.T) {
	a, b, c := suggestTrio(t, nil, nil, nil)
	d := newNode(t, "Dave", true)
	for _, n := range []*node{a, c} {
		n.add(d)
		d.add(n)
		connected(t, n, d)
	}
	if delivered, err := b.introduce(a, "", c); err != nil || !delivered {
		t.Fatalf("delivered %v, %v", delivered, err)
	}
	a.agree("", c)
	waitFor(t, "request at Carol", 15*time.Second, func() bool { return len(c.requests()) == 1 })
	waitFor(t, "Alice sees it sent", 10*time.Second, func() bool { return a.state(c).RequestSent })
	if via := a.state(c).RequestVia; via != b.id.ID {
		t.Fatalf("sent through %s", via.Fingerprint())
	}
	a.m.mu.Lock()
	f := a.m.friends[c.id.ID]
	asked := !f.introAt.IsZero() || !f.relayAt.IsZero()
	a.m.mu.Unlock()
	d.m.mu.Lock()
	passed := len(d.m.forwardPairs)
	d.m.mu.Unlock()
	if asked || passed != 0 {
		t.Fatalf("others were asked: %v, %d", asked, passed)
	}
}
