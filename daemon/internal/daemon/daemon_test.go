// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// TestStatusAndShutdown runs a real daemon in a temporary home and drives it
// over its control endpoint, like the CLI and GUI do.
func TestStatusAndShutdown(t *testing.T) {
	paths, err := config.ResolvePaths(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	endpoint := control.DefaultEndpoint(paths)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), Options{
			Paths:      paths,
			Config:     config.Default(),
			Endpoint:   endpoint,
			PeerListen: "127.0.0.1:0",
			Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
			Ready:      func() { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := control.Dial(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var st api.Status
	if err := c.Call(ctx, "daemon.status", nil, &st); err != nil {
		t.Fatal(err)
	}
	if st.Version != buildinfo.Version || st.APIVersion != buildinfo.APIVersion ||
		st.OS != runtime.GOOS || st.DataDir != paths.DataDir {
		t.Fatalf("unexpected status: %+v", st)
	}
	// A list even when empty: clients tell "no features" from an old
	// daemon that doesn't report them.
	if st.Features == nil || !slices.Equal(st.Features, buildinfo.APIFeatures) {
		t.Fatalf("features: %#v", st.Features)
	}

	var sub api.SubscribeResult
	if err := c.Call(ctx, "daemon.subscribe", api.SubscribeParams{Topics: []string{"friend", "download"}}, &sub); err != nil {
		t.Fatal(err)
	}
	if len(sub.Topics) != 2 || sub.Topics[0] != "download" {
		t.Fatalf("subscribe: %+v", sub)
	}
	if err := c.Call(ctx, "daemon.subscribe", nil, nil); err == nil {
		t.Fatal("subscribe without params should fail")
	}

	var ok bool
	if err := c.Call(ctx, "daemon.shutdown", nil, &ok); err != nil || !ok {
		t.Fatalf("shutdown: ok=%v err=%v", ok, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop after daemon.shutdown")
	}
}
