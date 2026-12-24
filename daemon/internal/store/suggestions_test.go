// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

func TestSuggestions(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	b, d, p, q, r := newPeer(t), newPeer(t), newPeer(t), newPeer(t), newPeer(t)
	sug := func(who *identity.Identity, note string, at time.Time) Suggestion {
		return Suggestion{ID: who.ID, PublicKey: who.Public, Name: "N", Note: note, ReceivedAt: at}
	}
	put := func(by *identity.Identity, limit int, list ...Suggestion) {
		t.Helper()
		if err := s.PutSuggestions(ctx, by.ID, list, limit); err != nil {
			t.Fatal(err)
		}
	}
	list := func(want int) []Suggestion {
		t.Helper()
		l, err := s.Suggestions(ctx)
		if err != nil || len(l) != want {
			t.Fatalf("suggestions %+v %v, want %d", l, err, want)
		}
		return l
	}
	put(b, 10, sug(p, "old", now))
	put(b, 10, sug(p, "new", now.Add(time.Minute)))
	if l := list(1); l[0].Note != "new" || l[0].By != b.ID || l[0].ID != p.ID {
		t.Fatalf("%+v", l)
	}
	// The limit counts per friend, and the oldest go.
	put(d, 2, sug(p, "", now), sug(q, "", now.Add(time.Second)), sug(r, "", now.Add(2*time.Second)))
	list(3)

	// Adding someone clears every suggestion of them.
	if err := s.AddFriend(ctx, Friend{ID: q.ID, PublicKey: q.Public, AddedAt: now, SuggestedBy: d.ID, RequestMessage: "hi"}); err != nil {
		t.Fatal(err)
	}
	if f, err := s.Friend(ctx, q.ID); err != nil || f.SuggestedBy != d.ID || f.RequestMessage != "hi" {
		t.Fatalf("%+v %v", f, err)
	}
	list(2)
	// So does blocking them, and removing whoever suggested them.
	if err := s.Block(ctx, BlockedPeer{ID: r.ID, PublicKey: r.Public, BlockedAt: now}); err != nil {
		t.Fatal(err)
	}
	list(1)
	if err := s.AddFriend(ctx, Friend{ID: b.ID, PublicKey: b.Public, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFriend(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	list(0)
	if err := s.DeleteFriend(ctx, b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting twice: %v", err)
	}
}

func TestIntroductions(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	a, c, d := newPeer(t), newPeer(t), newPeer(t)
	both := []identity.PeerID{c.ID, d.ID}
	if err := s.PutIntroductions(ctx, a.ID, both, "note", now); err != nil {
		t.Fatal(err)
	}
	if l, err := s.UnsentIntroductions(ctx, a.ID); err != nil || len(l) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	if err := s.IntroductionsSent(ctx, a.ID, both[:1], now); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.UnsentIntroductions(ctx, a.ID); len(l) != 1 || l[0].Target != d.ID {
		t.Fatalf("%+v", l)
	}
	if i, err := s.Introduction(ctx, a.ID, c.ID); err != nil || i.Note != "note" || !i.SentAt.Equal(now) {
		t.Fatalf("%+v %v", i, err)
	}
	// Only in that direction.
	if _, err := s.Introduction(ctx, c.ID, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reverse: %v", err)
	}
	if err := s.DeleteIntroductions(ctx, a.ID, both[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Introduction(ctx, a.ID, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if err := s.DeleteIntroductionsBefore(ctx, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.UnsentIntroductions(ctx, a.ID); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
}

// An introduced request keeps its introducer and texts when it's refreshed
// directly or through another friend.
func TestIntroducedRequestRefreshed(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	p, b, d := newPeer(t), newPeer(t), newPeer(t)
	base := FriendRequest{ID: p.ID, PublicKey: p.Public, Name: "P", ReceivedAt: now}
	intro := base
	intro.Via, intro.Introduced, intro.Note, intro.Message = b.ID, true, "note", "message"
	other := base
	other.Via = d.ID
	direct := base
	direct.LastAddr = "198.51.100.1:2"
	for _, r := range []FriendRequest{base, intro, other, direct} {
		if err := s.PutFriendRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.FriendRequest(ctx, p.ID)
	if err != nil || r.Via != b.ID || !r.Introduced || r.Note != "note" || r.Message != "message" || r.LastAddr != direct.LastAddr {
		t.Fatalf("%+v %v", r, err)
	}
}
