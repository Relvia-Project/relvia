// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// addStrangers makes n friends who never come online.
func (n *node) addStrangers(tb testing.TB, count int) []identity.PeerID {
	tb.Helper()
	var ids []identity.PeerID
	for i := range count {
		id, err := identity.Generate()
		if err != nil {
			tb.Fatal(err)
		}
		code := &identity.FriendCode{PublicKey: id.Public, ID: id.ID, DisplayName: fmt.Sprintf("Friend %d", i)}
		if _, err := n.m.AddFriend(context.Background(), code, ""); err != nil {
			tb.Fatal(err)
		}
		ids = append(ids, id.ID)
	}
	return ids
}

// IsFriend and FriendIDs answer what Friends does, without the statuses.
func TestFriendIDs(t *testing.T) {
	a := newNode(t, "Alice", false)
	if ids := a.m.FriendIDs(); len(ids) != 0 {
		t.Fatalf("no friends yet, got %v", ids)
	}
	ids := a.addStrangers(t, 3)
	got := a.m.FriendIDs()
	slices.SortFunc(got, identity.PeerID.Compare)
	want := slices.SortedFunc(slices.Values(ids), identity.PeerID.Compare)
	if !slices.Equal(got, want) {
		t.Fatalf("FriendIDs = %v, want %v", got, want)
	}
	for _, id := range ids {
		if !a.m.IsFriend(id) {
			t.Errorf("IsFriend(%s) = false", id)
		}
	}
	if a.m.IsFriend(a.id.ID) {
		t.Error("we are our own friend")
	}

	if err := a.m.RemoveFriend(context.Background(), ids[1]); err != nil {
		t.Fatal(err)
	}
	if a.m.IsFriend(ids[1]) || len(a.m.FriendIDs()) != 2 || slices.Contains(a.m.FriendIDs(), ids[1]) {
		t.Errorf("removed friend still listed: %v", a.m.FriendIDs())
	}
}

// BenchmarkFriendCheck is the check made for every chunk served, as it was
// (every friend's status, then a search) and as it is.
func BenchmarkFriendCheck(b *testing.B) {
	a := newNode(b, "Alice", false)
	ids := a.addStrangers(b, 200)
	last := ids[len(ids)-1]
	b.Run("Friends", func(b *testing.B) {
		for b.Loop() {
			found := false
			for _, st := range a.m.Friends() {
				if st.ID == last {
					found = true
				}
			}
			if !found {
				b.Fatal("not found")
			}
		}
	})
	b.Run("IsFriend", func(b *testing.B) {
		for b.Loop() {
			if !a.m.IsFriend(last) {
				b.Fatal("not found")
			}
		}
	})
}
