// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// TestServiceMode: a daemon running as the service says so in
// daemon.status, and refuses daemon.shutdown, which only the service
// manager may do.
func TestServiceMode(t *testing.T) {
	paths, err := config.ResolvePaths(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	endpoint := control.DefaultEndpoint(paths)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{
			Paths:        paths,
			Config:       config.Default(),
			Endpoint:     endpoint,
			PeerListen:   "127.0.0.1:0",
			Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
			Ready:        func() { close(ready) },
			Service:      true,
			serviceGroup: "S-1-5-32-545", // BUILTIN\Users, standing in for "Relvia Users"
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not start")
	}

	cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := control.Dial(cctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var st api.Status
	if err := c.Call(cctx, "daemon.status", nil, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Service {
		t.Fatal("daemon.status: service is false")
	}
	var rpcErr *control.Error
	if err := c.Call(cctx, "daemon.shutdown", nil, nil); !errors.As(err, &rpcErr) {
		t.Fatalf("daemon.shutdown: got %v, want an error", err)
	}
	select {
	case err := <-done:
		t.Fatalf("the daemon stopped after a refused daemon.shutdown: %v", err)
	case <-time.After(2 * shutdownDelay):
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop")
	}
}
