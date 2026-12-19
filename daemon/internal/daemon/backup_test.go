// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// TestIdentityMove: Alice backs up her identity, a fresh daemon imports
// it, restarts as Alice, and Bob sees her online again.
func TestIdentityMove(t *testing.T) {
	alice, stopAlice := startDaemonIn(t, t.TempDir(), "")
	bob := startDaemon(t, "")
	aID, bID := befriend(t, alice, bob)
	call[api.Identity](t, alice, "identity.setName", api.SetNameParams{Name: "Alice"})
	call[api.Friend](t, alice, "friends.rename", api.FriendRenameParams{ID: bID.ID, Nickname: "Bobby"})

	exp := call[api.IdentityExport](t, alice, "identity.export", api.IdentityExportParams{Passphrase: "pw"})
	if !exp.Encrypted || exp.Friends != 1 || exp.Fingerprint != aID.Fingerprint || strings.Contains(exp.Data, "Bobby") {
		t.Fatalf("export %+v", exp)
	}
	stopAlice()
	eventually(t, "Alice offline", func() bool { f, _ := friendState(t, bob, aID.ID); return f.State != api.FriendOnline })

	home := t.TempDir()
	c, _ := startDaemonIn(t, home, "")
	newID := call[api.Identity](t, c, "identity.get", nil)
	dry := call[api.IdentityImport](t, c, "identity.import", api.IdentityImportParams{Data: exp.Data, DryRun: true})
	if !dry.NeedsPassphrase {
		t.Fatalf("dry run without passphrase %+v", dry)
	}
	if err := c.Call(ctxT(t), "identity.import", api.IdentityImportParams{Data: exp.Data, Passphrase: "nope"}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("wrong passphrase: %v", err)
	}
	dry = call[api.IdentityImport](t, c, "identity.import", api.IdentityImportParams{Data: exp.Data, Passphrase: "pw", DryRun: true})
	if dry.Fingerprint != aID.Fingerprint || dry.Name != "Alice" || dry.NewFriends != 1 || dry.Same || dry.Restarting {
		t.Fatalf("dry run %+v", dry)
	}
	if got := call[api.Identity](t, c, "identity.get", nil); got.ID != newID.ID {
		t.Fatal("dry run changed the identity")
	}
	res := call[api.IdentityImport](t, c, "identity.import", api.IdentityImportParams{Data: exp.Data, Passphrase: "pw"})
	if !res.Restarting {
		t.Fatalf("import %+v", res)
	}

	// The daemon comes back as Alice, with Bob as a friend.
	paths, _ := config.ResolvePaths(home)
	var c2 *control.Client
	eventually(t, "daemon back", func() bool {
		cl, err := control.Dial(ctxT(t), control.DefaultEndpoint(paths))
		if err != nil {
			return false
		}
		var id api.Identity
		if cl.Call(ctxT(t), "identity.get", nil, &id) != nil || id.ID != aID.ID {
			cl.Close()
			return false
		}
		c2 = cl
		return true
	})
	defer c2.Close()
	if id := call[api.Identity](t, c2, "identity.get", nil); id.Name != "Alice" {
		t.Fatalf("name %q", id.Name)
	}
	eventually(t, "Bob and Alice online", func() bool {
		fa, _ := friendState(t, c2, bID.ID)
		fb, _ := friendState(t, bob, aID.ID)
		return fa.State == api.FriendOnline && fb.State == api.FriendOnline && fa.Nickname == "Bobby"
	})
	// The old key is kept next to the new one.
	if _, err := os.Stat(filepath.Join(paths.DataDir, "identity-key-"+newID.Fingerprint+".pem")); err != nil {
		t.Fatal(err)
	}
	// Importing the same backup again changes nothing and doesn't restart.
	again := call[api.IdentityImport](t, c2, "identity.import", api.IdentityImportParams{Data: exp.Data, Passphrase: "pw"})
	if !again.Same || again.NewFriends != 0 || again.Restarting {
		t.Fatalf("again %+v", again)
	}
	time.Sleep(shutdownDelay * 2)
	call[api.Identity](t, c2, "identity.get", nil)
}
