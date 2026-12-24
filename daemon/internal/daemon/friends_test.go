// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

func call[T any](t *testing.T, c *control.Client, method string, params any) T {
	t.Helper()
	var out T
	if err := c.Call(ctxT(t), method, params, &out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}

func friendState(t *testing.T, c *control.Client, id string) (api.Friend, bool) {
	t.Helper()
	for _, f := range call[[]api.Friend](t, c, "friends.list", nil) {
		if f.ID == id {
			return f, true
		}
	}
	return api.Friend{}, false
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	eventuallyWithin(t, 15*time.Second, what, cond)
}

// eventuallyWithin is eventually with its own deadline, for work that grows
// with the test's size, such as indexing thousands of files on a slow CI
// runner.
func eventuallyWithin(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// notifications records the methods of received events.
type notifications struct {
	mu     sync.Mutex
	events []string
	params []json.RawMessage
}

func (n *notifications) attach(c *control.Client) {
	c.OnNotification(func(method string, params json.RawMessage) {
		n.mu.Lock()
		n.events = append(n.events, method)
		n.params = append(n.params, params)
		n.mu.Unlock()
	})
}

func (n *notifications) has(pred func(method string, params json.RawMessage) bool) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, m := range n.events {
		if pred(m, n.params[i]) {
			return true
		}
	}
	return false
}

// TestFriendsEndToEnd is the Phase 1 exit test on loopback: two daemons
// befriend each other (one-way add plus request acceptance), connect, show
// online, and drop at once when one removes the other.
func TestFriendsEndToEnd(t *testing.T) {
	alice := startDaemon(t, "")
	bob := startDaemon(t, "")
	var aliceEvents notifications
	aliceEvents.attach(alice)
	call[api.SubscribeResult](t, alice, "daemon.subscribe", api.SubscribeParams{Topics: []string{"friend"}})

	call[api.Identity](t, alice, "identity.setName", api.SetNameParams{Name: "Alice"})
	call[api.Identity](t, bob, "identity.setName", api.SetNameParams{Name: "  Bob \x07"})
	aID := call[api.Identity](t, alice, "identity.get", nil)
	bID := call[api.Identity](t, bob, "identity.get", nil)
	if bID.Name != "Bob" || !strings.HasPrefix(bID.Fingerprint, "RLV-") || bID.ListenAddress == "" ||
		bID.ListenError != "" || len(bID.Addresses) == 0 {
		t.Fatalf("identity %+v", bID)
	}
	if err := alice.Call(ctxT(t), "identity.setName", api.SetNameParams{Name: " "}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("empty name: %v", err)
	}

	// Live validation of pasted codes.
	info := call[api.FriendCodeInfo](t, alice, "friends.parseCode", api.FriendCodeParams{Code: "Add me: " + bID.FriendCode})
	if info.Name != "Bob" || info.Fingerprint != bID.Fingerprint || info.IsSelf || info.IsFriend {
		t.Fatalf("parseCode %+v", info)
	}
	if self := call[api.FriendCodeInfo](t, alice, "friends.parseCode", api.FriendCodeParams{Code: aID.FriendCode}); !self.IsSelf {
		t.Fatal("own code not flagged")
	}
	if err := alice.Call(ctxT(t), "friends.parseCode", api.FriendCodeParams{Code: "relvia1:zzzz"}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("bad code: %v", err)
	}
	if err := alice.Call(ctxT(t), "friends.add", api.FriendCodeParams{Code: aID.FriendCode}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("adding self: %v", err)
	}

	// Alice adds Bob; Bob gets a request (on by default) and accepts it by
	// fingerprint.
	added := call[api.Friend](t, alice, "friends.add", api.FriendCodeParams{Code: bID.FriendCode, Nickname: "Bobby"})
	if added.ID != bID.ID || added.Nickname != "Bobby" || added.State == api.FriendOnline {
		t.Fatalf("added %+v", added)
	}
	var reqs []api.FriendRequest
	eventually(t, "Bob's friend request", func() bool {
		reqs = call[[]api.FriendRequest](t, bob, "friends.requests", nil)
		return len(reqs) == 1
	})
	if reqs[0].ID != aID.ID || reqs[0].Name != "Alice" {
		t.Fatalf("request %+v", reqs[0])
	}
	eventually(t, "Alice sees the request was sent", func() bool {
		f, _ := friendState(t, alice, bID.ID)
		return f.RequestSent
	})
	call[api.Friend](t, bob, "friends.acceptRequest", api.FriendIDParams{ID: aID.Fingerprint})

	eventually(t, "both online", func() bool {
		a, _ := friendState(t, alice, bID.ID)
		b, _ := friendState(t, bob, aID.ID)
		return a.State == api.FriendOnline && b.State == api.FriendOnline && a.LatencyMs != nil
	})
	eventually(t, "online event at Alice", func() bool {
		return aliceEvents.has(func(m string, p json.RawMessage) bool {
			var f api.Friend
			return m == "friend.status" && json.Unmarshal(p, &f) == nil && f.ID == bID.ID && f.State == api.FriendOnline
		})
	})

	// Renaming ourselves reaches the friend; nicknames are local.
	call[api.Identity](t, alice, "identity.setName", api.SetNameParams{Name: "Alice L"})
	eventually(t, "new name at Bob", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.Name == "Alice L"
	})
	r := call[api.Friend](t, bob, "friends.rename", api.FriendRenameParams{ID: aID.ID[:6], Nickname: "Ally"})
	if r.Nickname != "Ally" || r.Name != "Alice L" {
		t.Fatalf("rename %+v", r)
	}

	// Alice removes Bob: his side drops at once.
	removedAt := time.Now()
	call[bool](t, alice, "friends.remove", api.FriendIDParams{ID: bID.ID})
	eventually(t, "Bob sees Alice offline", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.State != api.FriendOnline
	})
	if d := time.Since(removedAt); d > 2*time.Second {
		t.Errorf("drop took %v", d)
	}
	if _, ok := friendState(t, alice, bID.ID); ok {
		t.Fatal("Bob still listed at Alice")
	}
	if err := alice.Call(ctxT(t), "friends.remove", api.FriendIDParams{ID: bID.ID}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("second remove: %v", err)
	}

	// Bob keeps trying and shows up as a request at Alice; she blocks him.
	eventually(t, "Bob's request at Alice", func() bool {
		return len(call[[]api.FriendRequest](t, alice, "friends.requests", nil)) == 1
	})
	call[bool](t, alice, "friends.block", api.FriendIDParams{ID: bID.Fingerprint})
	if n := len(call[[]api.FriendRequest](t, alice, "friends.requests", nil)); n != 0 {
		t.Fatalf("%d requests after block", n)
	}
	blocked := call[[]api.BlockedPeer](t, alice, "friends.blocked", nil)
	if len(blocked) != 1 || blocked[0].ID != bID.ID {
		t.Fatalf("blocked %+v", blocked)
	}
	if info := call[api.FriendCodeInfo](t, alice, "friends.parseCode", api.FriendCodeParams{Code: bID.FriendCode}); !info.IsBlocked {
		t.Fatal("parseCode doesn't report the block")
	}
	call[bool](t, alice, "friends.unblock", api.FriendIDParams{ID: bID.ID})

	// Settings.
	if s := call[api.FriendSettings](t, alice, "friends.getSettings", nil); !s.AcceptRequests {
		t.Fatal("friend requests should be on by default")
	}
	call[api.FriendSettings](t, alice, "friends.setSettings", api.FriendSettings{AcceptRequests: false})
	if s := call[api.FriendSettings](t, alice, "friends.getSettings", nil); s.AcceptRequests {
		t.Fatal("setting not saved")
	}
}

func TestResolveAmbiguity(t *testing.T) {
	c := startDaemon(t, "")
	if err := c.Call(ctxT(t), "friends.remove", api.FriendIDParams{ID: "ab"}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("short ID: %v", err)
	}
	if err := c.Call(ctxT(t), "friends.remove", api.FriendIDParams{ID: "RLV-0000-0000"}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("unknown ID: %v", err)
	}
}

func TestRejectAllRequests(t *testing.T) {
	alice := startDaemon(t, "")
	if st := call[api.Status](t, alice, "daemon.status", nil); !slices.Contains(st.Features, "friends.rejectAll") {
		t.Fatalf("features %v", st.Features)
	}
	var events notifications
	events.attach(alice)
	call[api.SubscribeResult](t, alice, "daemon.subscribe", api.SubscribeParams{Topics: []string{"friend"}})
	aID := call[api.Identity](t, alice, "identity.get", nil)
	for range 2 {
		call[api.Friend](t, startDaemon(t, ""), "friends.add", api.FriendCodeParams{Code: aID.FriendCode})
	}
	eventually(t, "two requests", func() bool {
		return len(call[[]api.FriendRequest](t, alice, "friends.requests", nil)) == 2
	})
	if r := call[api.RejectAllResult](t, alice, "friends.rejectAll", nil); r.Rejected != 2 {
		t.Fatalf("rejected %d", r.Rejected)
	}
	if n := len(call[[]api.FriendRequest](t, alice, "friends.requests", nil)); n != 0 {
		t.Fatalf("%d requests left", n)
	}
	eventually(t, "count event", func() bool {
		return events.has(func(m string, p json.RawMessage) bool {
			var c api.RequestsChanged
			return m == "friend.requestsChanged" && json.Unmarshal(p, &c) == nil && c.Count == 0
		})
	})
}

// A full ID resolves only among the candidates, like a prefix; shares
// still accept anyone's.
func TestResolveFullID(t *testing.T) {
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(id.ID.String(), nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("stranger's full ID: %v", err)
	}
	if got, err := resolve(id.ID.String(), []identity.PeerID{id.ID}); err != nil || got != id.ID {
		t.Fatalf("friend's full ID: %v, %v", got, err)
	}
	c := startDaemon(t, "")
	sh := call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: t.TempDir(), Name: "S"})
	got := call[api.Share](t, c, "shares.update", api.ShareUpdateParams{ID: sh.ID, Friends: &[]string{id.ID.String()}})
	if len(got.Friends) != 1 || got.Friends[0] != id.ID.String() {
		t.Fatalf("share %+v", got)
	}
}

// Who passed a request on reaches clients by ID, and is absent otherwise.
func TestRequestViaToAPI(t *testing.T) {
	a, _ := identity.Generate()
	b, _ := identity.Generate()
	direct := toAPIRequest(store.FriendRequest{ID: a.ID, Name: "Alice", LastAddr: "192.0.2.1:5"})
	if direct.Via != "" || direct.Address != "192.0.2.1:5" {
		t.Fatalf("direct request %+v", direct)
	}
	if r := toAPIRequest(store.FriendRequest{ID: a.ID, Name: "Alice", Via: b.ID}); r.Via != b.ID.String() {
		t.Fatalf("passed-on request %+v", r)
	}
	st := peer.FriendStatus{Friend: store.Friend{ID: a.ID}, RequestSent: true, RequestVia: b.ID}
	if f := toAPIFriend(st); !f.RequestSent || f.RequestVia != b.ID.String() {
		t.Fatalf("friend %+v", f)
	}
	if f := toAPIFriend(peer.FriendStatus{Friend: store.Friend{ID: a.ID}, RequestSent: true}); f.RequestVia != "" {
		t.Fatalf("direct request sent: %+v", f)
	}
	raw, _ := json.Marshal(direct)
	if strings.Contains(string(raw), `"via"`) {
		t.Fatalf("via sent for a direct request: %s", raw)
	}
}

// TestIntroduceFriends goes through an introduction over the control API:
// Bob introduces Alice to Carol, Alice agrees and Carol accepts.
func TestIntroduceFriends(t *testing.T) {
	alice, bob, carol := startDaemon(t, ""), startDaemon(t, ""), startDaemon(t, "")
	ids := map[*control.Client]api.Identity{}
	for c, name := range map[*control.Client]string{alice: "Alice", bob: "Bob", carol: "Carol"} {
		ids[c] = call[api.Identity](t, c, "identity.setName", api.SetNameParams{Name: name})
	}
	aID, bID, cID := ids[alice], ids[bob], ids[carol]
	for _, c := range []*control.Client{alice, carol} {
		call[api.Friend](t, c, "friends.add", api.FriendCodeParams{Code: bID.FriendCode})
		call[api.Friend](t, bob, "friends.add", api.FriendCodeParams{Code: ids[c].FriendCode})
	}
	eventually(t, "Bob connected to both", func() bool {
		a, _ := friendState(t, bob, aID.ID)
		c, _ := friendState(t, bob, cID.ID)
		return a.State == api.FriendOnline && c.State == api.FriendOnline
	})
	var events notifications
	events.attach(alice)
	call[api.SubscribeResult](t, alice, "daemon.subscribe", api.SubscribeParams{Topics: []string{"friend"}})

	if err := bob.Call(ctxT(t), "friends.introduce", api.IntroduceParams{ID: aID.ID}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("nobody to introduce to: %v", err)
	}
	r := call[api.IntroduceResult](t, bob, "friends.introduce",
		api.IntroduceParams{ID: aID.Fingerprint, To: []string{cID.ID}, Note: "You both climb"})
	if r.State != api.IntroductionDelivered {
		t.Fatalf("introduce %+v", r)
	}
	eventually(t, "event at Alice", func() bool {
		return events.has(func(m string, _ json.RawMessage) bool { return m == "friend.suggestionsChanged" })
	})
	list := call[[]api.Suggestion](t, alice, "friends.suggestions", nil)
	if len(list) != 1 || list[0].ID != cID.ID || list[0].Name != "Carol" || len(list[0].From) != 1 ||
		list[0].From[0].By != bID.ID || list[0].From[0].Note != "You both climb" {
		t.Fatalf("suggestions %+v", list)
	}
	if err := alice.Call(ctxT(t), "friends.acceptSuggestions", api.AcceptSuggestionsParams{IDs: []string{bID.ID}}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("accepting someone not suggested: %v", err)
	}
	if n := call[api.AcceptSuggestionsResult](t, alice, "friends.acceptSuggestions",
		api.AcceptSuggestionsParams{IDs: []string{cID.Fingerprint}, Message: "Hi!"}); n.Added != 1 {
		t.Fatalf("added %+v", n)
	}
	if f, _ := friendState(t, alice, cID.ID); f.SuggestedBy != bID.ID {
		t.Fatalf("Carol at Alice: %+v", f)
	}
	var reqs []api.FriendRequest
	eventually(t, "Carol's friend request", func() bool {
		reqs = call[[]api.FriendRequest](t, carol, "friends.requests", nil)
		return len(reqs) == 1
	})
	if q := reqs[0]; q.ID != aID.ID || q.Via != bID.ID || !q.Introduced || q.Note != "You both climb" || q.Message != "Hi!" {
		t.Fatalf("request %+v", q)
	}
	call[api.Friend](t, carol, "friends.acceptRequest", api.FriendIDParams{ID: aID.ID})
	eventually(t, "Alice and Carol online", func() bool {
		f, _ := friendState(t, alice, cID.ID)
		return f.State == api.FriendOnline
	})
}
