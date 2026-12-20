// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"net"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

func testPipe() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return `\\.\pipe\relvia-test-` + hex.EncodeToString(b)
}

func acceptAll(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
	}
}

// TestDialFallback: with no daemon of our own, the CLI uses the Windows
// service, and explains when its group doesn't include us.
func TestDialFallback(t *testing.T) {
	old := serviceEndpoint
	t.Cleanup(func() { serviceEndpoint = old })
	ours := testPipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Neither runs: the error is about our own endpoint.
	serviceEndpoint = testPipe()
	if _, used, err := dialFallback(ctx, ours, true); !errors.Is(err, fs.ErrNotExist) || used != ours {
		t.Fatalf("nothing running: used %s, err %v", used, err)
	}

	// The service runs.
	l, err := control.ListenLocal(serviceEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go acceptAll(l)
	c, used, err := dialFallback(ctx, ours, true)
	if err != nil || used != serviceEndpoint {
		t.Fatalf("service running: used %s, err %v", used, err)
	}
	c.Close()
	// Not when an endpoint was chosen.
	if _, _, err := dialFallback(ctx, ours, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("without fallback: %v", err)
	}

	// The service runs, but its pipe isn't open to us.
	serviceEndpoint = testPipe()
	denied, err := winio.ListenPipe(serviceEndpoint, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)"})
	if err != nil {
		t.Fatal(err)
	}
	defer denied.Close()
	go acceptAll(denied)
	var de *serviceDeniedError
	if _, _, err := dialFallback(ctx, ours, true); !errors.As(err, &de) {
		t.Fatalf("service not open to us: got %v, want serviceDeniedError", err)
	}
}
