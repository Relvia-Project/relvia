// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/remote"
)

// startDaemon runs a daemon in a temp home and returns a local client.
func startDaemon(t *testing.T, remoteListen string) *control.Client {
	t.Helper()
	c, _ := startDaemonIn(t, t.TempDir(), remoteListen)
	return c
}

// startDaemonIn runs a daemon with its home in dir. stop shuts it down
// (also done at the end of the test) so another can start on the same data.
func startDaemonIn(t *testing.T, dir, remoteListen string) (c *control.Client, stop func()) {
	t.Helper()
	return startDaemonWith(t, dir, remoteListen, nil)
}

// startDaemonWith is startDaemonIn with setup, if not nil, changing the
// options first.
func startDaemonWith(t *testing.T, dir, remoteListen string, setup func(*Options)) (c *control.Client, stop func()) {
	t.Helper()
	paths, err := config.ResolvePaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	endpoint := control.DefaultEndpoint(paths)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	opts := Options{
		Paths: paths, Config: config.Default(), Endpoint: endpoint,
		Log:          testLog(),
		RemoteListen: remoteListen,
		PeerListen:   "127.0.0.1:0",
		Ready:        func() { close(ready) },
	}
	if setup != nil {
		setup(&opts)
	}
	go func() { done <- Run(ctx, opts) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not start")
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			if c != nil {
				c.Close()
			}
			cancel()
			if err := <-done; err != nil {
				t.Errorf("Run: %v", err)
			}
		})
	}
	t.Cleanup(stop)
	c, err = control.Dial(ctxT(t), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return c, stop
}

func testLog() *slog.Logger {
	if os.Getenv("RELVIA_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func rpcCode(err error) int {
	var e *control.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

func TestRemotePairLoginRevoke(t *testing.T) {
	local := startDaemon(t, "127.0.0.1:0")
	ctx := ctxT(t)

	var st api.RemoteStatus
	if err := local.Call(ctx, "remote.status", nil, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Listening || !st.ManagedByCommandLine || st.Address == "" {
		t.Fatalf("status %+v", st)
	}
	// Command-line managed: configure is refused.
	if err := local.Call(ctx, "remote.configure", api.RemoteConfigureParams{Enabled: false}, nil); err == nil {
		t.Fatal("configure allowed while managed by command line")
	}

	var pc api.PairingCode
	if err := local.Call(ctx, "remote.createPairingCode", nil, &pc); err != nil {
		t.Fatal(err)
	}
	code, ok := remote.NormalizeCode(pc.Code)
	if !ok || !pc.Listening {
		t.Fatalf("pairing code %+v", pc)
	}

	// A wrong proof fails and the connection is dropped (one attempt each).
	bad, fp, err := control.DialTLS(ctx, st.Address, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = bad.Call(ctx, "pair.prove", api.PairProveParams{
		Proof: base64.StdEncoding.EncodeToString(remote.ControllerProof("000000000000", fp)), Name: "evil",
	}, nil)
	if rpcCode(err) != control.CodeUnauthorized {
		t.Fatalf("bad proof: %v", err)
	}
	select {
	case <-bad.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("connection not closed after failed pairing")
	}

	// Pair for real.
	c, fp, err := control.DialTLS(ctx, st.Address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "daemon.status", nil, nil); rpcCode(err) != control.CodeUnauthorized {
		t.Fatalf("unauthenticated status call: %v", err)
	}
	var res api.PairProveResult
	if err := c.Call(ctx, "pair.prove", api.PairProveParams{
		Proof: base64.StdEncoding.EncodeToString(remote.ControllerProof(code, fp)), Name: "Desktop\x07 PC",
	}, &res); err != nil {
		t.Fatal(err)
	}
	dp, _ := base64.StdEncoding.DecodeString(res.DaemonProof)
	if !bytes.Equal(dp, remote.DaemonProof(code, fp)) {
		t.Fatal("daemon proof does not verify")
	}
	if err := c.Call(ctx, "daemon.status", nil, nil); err != nil {
		t.Fatalf("paired session not authorized: %v", err)
	}
	c.Close()

	// Pinned reconnect + login.
	c2, _, err := control.DialTLS(ctx, st.Address, fp)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if err := c2.Call(ctx, "auth.login", api.LoginParams{ControllerID: res.ControllerID, Token: "wrong"}, nil); rpcCode(err) != control.CodeUnauthorized {
		t.Fatalf("wrong token: %v", err)
	}
	if err := c2.Call(ctx, "auth.login", api.LoginParams{ControllerID: res.ControllerID, Token: res.Token}, nil); err != nil {
		t.Fatal(err)
	}
	var list []api.Controller
	if err := c2.Call(ctx, "controllers.list", nil, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "Desktop PC" || !list[0].Current || !list[0].Connected {
		t.Fatalf("controllers %+v", list)
	}

	// A different pinned fingerprint is rejected before anything is sent.
	if _, _, err := control.DialTLS(ctx, st.Address, bytes.Repeat([]byte{1}, 32)); err == nil {
		t.Fatal("connected despite fingerprint mismatch")
	}

	// Revoking (from the local GUI) cuts the remote session and its token.
	if err := local.Call(ctx, "controllers.revoke", api.ControllerIDParams{ID: res.ControllerID}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c2.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("revoked controller still connected")
	}
	c3, _, err := control.DialTLS(ctx, st.Address, fp)
	if err != nil {
		t.Fatal(err)
	}
	defer c3.Close()
	if err := c3.Call(ctx, "auth.login", api.LoginParams{ControllerID: res.ControllerID, Token: res.Token}, nil); rpcCode(err) != control.CodeUnauthorized {
		t.Fatalf("revoked token accepted: %v", err)
	}
}

func TestRemoteConfigure(t *testing.T) {
	local := startDaemon(t, "")
	ctx := ctxT(t)
	var st api.RemoteStatus
	if err := local.Call(ctx, "remote.status", nil, &st); err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.Listening || st.Listen != remote.DefaultListen {
		t.Fatalf("default status %+v", st)
	}
	if err := local.Call(ctx, "remote.configure", api.RemoteConfigureParams{Enabled: true, Listen: "nonsense"}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("bad address: %v", err)
	}
	if err := local.Call(ctx, "remote.configure", api.RemoteConfigureParams{Enabled: true, Listen: "127.0.0.1:0"}, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Listening || st.Address == "" {
		t.Fatalf("after enable %+v", st)
	}
	if err := local.Call(ctx, "remote.configure", api.RemoteConfigureParams{Enabled: false, Listen: "127.0.0.1:0"}, &st); err != nil {
		t.Fatal(err)
	}
	if st.Listening {
		t.Fatalf("after disable %+v", st)
	}
}

func TestFSListDirectory(t *testing.T) {
	local := startDaemon(t, "")
	ctx := ctxT(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Zeta"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var ls api.FSListing
	if err := local.Call(ctx, "fs.listDirectory", api.FSListParams{Path: dir}, &ls); err != nil {
		t.Fatal(err)
	}
	if len(ls.Entries) != 3 || ls.Entries[0].Name != "Zeta" || !ls.Entries[0].IsDir {
		t.Fatalf("entries %+v", ls.Entries)
	}
	for _, e := range ls.Entries {
		if e.Name == "alpha.txt" && e.Size != 5 {
			t.Errorf("size %d", e.Size)
		}
		if e.Name == ".hidden" && !e.Hidden {
			t.Error(".hidden not flagged hidden")
		}
	}
	if ls.Parent == "" {
		t.Error("missing parent")
	}
	if err := local.Call(ctx, "fs.listDirectory", api.FSListParams{Path: dir, DirsOnly: true}, &ls); err != nil {
		t.Fatal(err)
	}
	if len(ls.Entries) != 1 {
		t.Fatalf("dirsOnly entries %+v", ls.Entries)
	}
	if err := local.Call(ctx, "fs.listDirectory", api.FSListParams{Path: "relative"}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("relative path: %v", err)
	}
	var roots []api.FSRoot
	if err := local.Call(ctx, "fs.roots", nil, &roots); err != nil || len(roots) == 0 {
		t.Fatalf("roots %v %v", roots, err)
	}
}
