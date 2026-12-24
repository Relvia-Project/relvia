// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

func newPeer(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFriendsCRUD(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newPeer(t)
	now := time.Unix(1_800_000_000, 0).UTC()

	f := Friend{ID: p.ID, PublicKey: p.Public, Name: "Alice", Addresses: []string{"192.0.2.1:47530"}, AddedAt: now}
	if err := s.AddFriend(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.AddFriend(ctx, f); !errors.Is(err, ErrExists) {
		t.Fatalf("second add: %v", err)
	}
	got, err := s.Friend(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Alice" || got.Addresses[0] != "192.0.2.1:47530" || !got.AddedAt.Equal(now) || !got.LastSeenAt.IsZero() {
		t.Fatalf("got %+v", got)
	}

	if err := s.SetFriendNickname(ctx, p.ID, "Ally"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateFriendProfile(ctx, p.ID, "Alice B", []string{"[2001:db8::1]:1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchFriend(ctx, p.ID, "192.0.2.9:5", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFriendReach(ctx, p.ID, 3, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFriendFails(ctx, p.ID, 4); err != nil {
		t.Fatal(err)
	}
	list, err := s.Friends(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("Friends: %v %v", list, err)
	}
	got = list[0]
	if got.Nickname != "Ally" || got.Name != "Alice B" || got.Addresses[0] != "[2001:db8::1]:1" ||
		got.LastAddr != "192.0.2.9:5" || !got.LastSeenAt.Equal(now.Add(time.Hour)) ||
		got.ReachClass != 3 || got.ReachPort != 2 || got.ReachFails != 4 {
		t.Fatalf("updated %+v", got)
	}

	if err := s.DeleteFriend(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFriend(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := s.Friend(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Friend after delete: %v", err)
	}
}

func TestRequestsAndBlocking(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newPeer(t)
	now := time.Unix(1_800_000_000, 0).UTC()

	r := FriendRequest{ID: p.ID, PublicKey: p.Public, Name: "Mallory", ReceivedAt: now, LastAddr: "198.51.100.1:2"}
	if err := s.PutFriendRequest(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Name, r.ReceivedAt = "Mal", now.Add(time.Minute)
	if err := s.PutFriendRequest(ctx, r); err != nil { // refresh, not duplicate
		t.Fatal(err)
	}
	reqs, err := s.FriendRequests(ctx)
	if err != nil || len(reqs) != 1 || reqs[0].Name != "Mal" || !reqs[0].ReceivedAt.Equal(now.Add(time.Minute)) ||
		!reqs[0].FirstReceivedAt.Equal(now) {
		t.Fatalf("requests %+v %v", reqs, err)
	}

	// Blocking removes the request.
	if err := s.Block(ctx, BlockedPeer{ID: p.ID, PublicKey: p.Public, Name: "Mal", BlockedAt: now}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountFriendRequests(ctx); n != 0 {
		t.Fatalf("%d requests after block", n)
	}
	if b, err := s.IsBlocked(ctx, p.ID); err != nil || !b {
		t.Fatalf("IsBlocked = %v, %v", b, err)
	}
	bl, err := s.BlockedPeers(ctx)
	if err != nil || len(bl) != 1 || bl[0].Name != "Mal" {
		t.Fatalf("blocked %+v %v", bl, err)
	}

	// Adding as a friend lifts the block; accepting removes the request.
	q := newPeer(t)
	if err := s.PutFriendRequest(ctx, FriendRequest{ID: q.ID, PublicKey: q.Public, Name: "Q", ReceivedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []*identity.Identity{p, q} {
		if err := s.AddFriend(ctx, Friend{ID: id.ID, PublicKey: id.Public, Name: "x", AddedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := s.IsBlocked(ctx, p.ID); b {
		t.Fatal("still blocked after AddFriend")
	}
	if n, _ := s.CountFriendRequests(ctx); n != 0 {
		t.Fatal("request kept after AddFriend")
	}

	// Blocking a friend removes them.
	if err := s.Block(ctx, BlockedPeer{ID: q.ID, PublicKey: q.Public, Name: "Q", BlockedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Friend(ctx, q.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("blocked friend still a friend")
	}
	if err := s.Unblock(ctx, q.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Unblock(ctx, q.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second unblock: %v", err)
	}
}

// A request passed on by a friend records who passed it on, and a later
// one keeps the address the last direct attempt came from.
func TestRequestVia(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p, b := newPeer(t), newPeer(t)
	now := time.Unix(1_800_000_000, 0).UTC()

	direct := FriendRequest{ID: p.ID, PublicKey: p.Public, Name: "P", ReceivedAt: now, LastAddr: "198.51.100.1:2"}
	if err := s.PutFriendRequest(ctx, direct); err != nil {
		t.Fatal(err)
	}
	if r, err := s.FriendRequest(ctx, p.ID); err != nil || r.Via != (identity.PeerID{}) {
		t.Fatalf("direct request %+v %v", r, err)
	}
	forwarded := FriendRequest{ID: p.ID, PublicKey: p.Public, Name: "P", ReceivedAt: now.Add(time.Minute), Via: b.ID}
	if err := s.PutFriendRequest(ctx, forwarded); err != nil {
		t.Fatal(err)
	}
	r, err := s.FriendRequest(ctx, p.ID)
	if err != nil || r.Via != b.ID || r.LastAddr != direct.LastAddr {
		t.Fatalf("forwarded request %+v %v", r, err)
	}
	// A direct attempt again: no longer "via" anyone.
	direct.ReceivedAt = now.Add(2 * time.Minute)
	if err := s.PutFriendRequest(ctx, direct); err != nil {
		t.Fatal(err)
	}
	if reqs, err := s.FriendRequests(ctx); err != nil || len(reqs) != 1 || reqs[0].Via != (identity.PeerID{}) {
		t.Fatalf("requests %+v %v", reqs, err)
	}
}

// Migration 15: of the requests already there, the latest attempt is all we
// know.
func TestFirstReceivedMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relvia.db")
	ctx := context.Background()
	all := migrations
	migrations = all[:14]
	s, err := Open(ctx, path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO friend_requests (peer_id, public_key, name, received_at) VALUES (?, ?, 'P', 1800000000)`,
		p.ID[:], []byte(p.Public)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.FriendRequest(ctx, p.ID)
	if err != nil || !r.FirstReceivedAt.Equal(time.Unix(1_800_000_000, 0)) {
		t.Fatalf("request %+v %v", r, err)
	}
}

func TestRejectedRequests(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	p, q := newPeer(t), newPeer(t)
	rejected := func(id identity.PeerID) bool {
		t.Helper()
		r, err := s.RequestRejected(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, x := range []*identity.Identity{p, q} {
		if err := s.PutFriendRequest(ctx, FriendRequest{ID: x.ID, PublicKey: x.Public, ReceivedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RejectFriendRequest(ctx, p.ID, now); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountFriendRequests(ctx); n != 1 || !rejected(p.ID) || rejected(q.ID) {
		t.Fatalf("%d requests left, rejected %v %v", n, rejected(p.ID), rejected(q.ID))
	}
	if err := s.RejectFriendRequest(ctx, p.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second reject: %v", err)
	}
	if n, err := s.RejectFriendRequests(ctx, now.Add(time.Hour)); err != nil || n != 1 || !rejected(q.ID) {
		t.Fatalf("reject all: %d %v", n, err)
	}
	if err := s.ForgetRejectionsBefore(ctx, now.Add(time.Minute)); err != nil || rejected(p.ID) || !rejected(q.ID) {
		t.Fatalf("forgetting: %v", err)
	}
	// Adding someone ourselves takes the rejection back.
	if err := s.AddFriend(ctx, Friend{ID: q.ID, PublicKey: q.Public, AddedAt: now}); err != nil || rejected(q.ID) {
		t.Fatalf("still rejected as a friend: %v", err)
	}
}

// Requests are repeated all the time: that keeps the order they came in.
func TestFriendRequestOrder(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	var reqs []FriendRequest
	for i := range 3 {
		p := newPeer(t)
		reqs = append(reqs, FriendRequest{ID: p.ID, PublicKey: p.Public, ReceivedAt: now.Add(time.Duration(i) * time.Second)})
	}
	for i, n := range []int{0, 1, 2, 1, 0, 2, 0} {
		reqs[n].ReceivedAt = now.Add(time.Duration(i) * time.Minute)
		if err := s.PutFriendRequest(ctx, reqs[n]); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.FriendRequests(ctx)
	if err != nil || len(got) != 3 || got[0].ID != reqs[2].ID || got[1].ID != reqs[1].ID || got[2].ID != reqs[0].ID {
		t.Fatalf("order %+v %v", got, err)
	}
}

func TestDeleteFriendRequests(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	put := func(age time.Duration) identity.PeerID {
		p := newPeer(t)
		if err := s.PutFriendRequest(ctx, FriendRequest{ID: p.ID, PublicKey: p.Public, ReceivedAt: now.Add(-age)}); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	put(48 * time.Hour)
	put(25 * time.Hour)
	fresh := put(time.Hour)

	if n, err := s.DeleteFriendRequestsBefore(ctx, now.Add(-24*time.Hour)); err != nil || n != 2 {
		t.Fatalf("expired: %d, %v", n, err)
	}
	if reqs, _ := s.FriendRequests(ctx); len(reqs) != 1 || reqs[0].ID != fresh {
		t.Fatalf("left %+v", reqs)
	}
	put(time.Minute)
	if n, err := s.RejectFriendRequests(ctx, now); err != nil || n != 2 {
		t.Fatalf("all: %d, %v", n, err)
	}
	if n, _ := s.CountFriendRequests(ctx); n != 0 {
		t.Fatalf("%d left", n)
	}
}
