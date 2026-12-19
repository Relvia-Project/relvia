// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// lockDB takes the database's write lock from another connection, as a
// big indexing commit does, until the returned function is called.
func (n *node) lockDB(tb testing.TB) (release func()) {
	tb.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(n.dir, "relvia.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		tb.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		tb.Fatal(err)
	}
	return func() {
		conn.ExecContext(context.Background(), "ROLLBACK")
		conn.Close()
		db.Close()
	}
}

// Changing the friend list waits for the database without holding the
// lock that handshakes, uploads and status calls need.
func TestFriendOpsDontBlockOnTheDatabase(t *testing.T) {
	a := newNode(t, "Alice", false)
	ids := a.addStrangers(t, 3)
	newcomer, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, op := range []struct {
		name string
		run  func() error
	}{
		{"rename", func() error { return a.m.RenameFriend(ctx, ids[0], "Nick") }},
		{"limits", func() error { return a.m.SetFriendLimits(ctx, ids[0], 1000, 2000) }},
		{"add", func() error {
			_, err := a.m.AddFriend(ctx, &identity.FriendCode{PublicKey: newcomer.Public, ID: newcomer.ID}, "")
			return err
		}},
		{"remove", func() error { return a.m.RemoveFriend(ctx, ids[1]) }},
		{"block", func() error { return a.m.Block(ctx, ids[2]) }},
		{"unblock", func() error { return a.m.Unblock(ctx, ids[2]) }},
	} {
		release := a.lockDB(t)
		done := make(chan error, 1)
		go func() { done <- op.run() }()
		time.Sleep(100 * time.Millisecond) // let it reach the database
		start := time.Now()
		a.m.IsFriend(ids[0])
		a.m.Friends()
		if d := time.Since(start); d > time.Second {
			t.Errorf("%s: the manager was locked for %v while it waited for the database", op.name, d)
		}
		release()
		if err := <-done; err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
	}

	st, _ := a.m.Friend(ids[0])
	if st.Nickname != "Nick" || st.UploadLimit != 1000 || st.DownloadLimit != 2000 {
		t.Errorf("friend %+v", st.Friend)
	}
	if !a.m.IsFriend(newcomer.ID) || a.m.IsFriend(ids[1]) || a.m.IsFriend(ids[2]) {
		t.Errorf("friends now %v", a.m.FriendIDs())
	}
	if blocked, _ := a.db.BlockedPeers(ctx); len(blocked) != 0 {
		t.Errorf("still blocked: %+v", blocked)
	}
}
