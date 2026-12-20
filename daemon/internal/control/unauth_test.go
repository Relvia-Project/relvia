// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// startRemoteServer serves remote sessions over plain TCP (no TLS) with a
// public "auth" method that authorizes the session and an "echo" method
// that needs authorization. setup, if not nil, can change the limits.
func startRemoteServer(t *testing.T, setup func(*Server)) string {
	t.Helper()
	srv := NewServer(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if setup != nil {
		setup(srv)
	}
	srv.RegisterPublic("auth", func(_ context.Context, s *Session, _ json.RawMessage) (any, error) {
		s.Authorize("c")
		return true, nil
	})
	srv.Register("echo", func(_ context.Context, _ *Session, p json.RawMessage) (any, error) {
		return p, nil
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, l, ServeOptions{Remote: true}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
		srv.Wait()
	})
	return l.Addr().String()
}

type rawConn struct {
	t  *testing.T
	c  net.Conn
	rd *bufio.Reader
}

func dialRaw(t *testing.T, addr string) *rawConn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &rawConn{t: t, c: c, rd: bufio.NewReaderSize(c, MaxMessageSize)}
}

// call sends a request and returns the reply line, or "" if the server
// closed the connection.
func (r *rawConn) call(method, params string) string {
	r.t.Helper()
	_ = r.c.SetDeadline(time.Now().Add(5 * time.Second))
	line := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + "}\n"
	if _, err := r.c.Write([]byte(line)); err != nil {
		return ""
	}
	reply, err := r.rd.ReadString('\n')
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			r.t.Fatal("no reply and the connection is still open")
		}
		return ""
	}
	return reply
}

// TestUnauthenticatedLimits: one address gets only a few unauthenticated
// sessions at once, a session that authorizes frees its slot, and lines
// are short until the session authorizes.
func TestUnauthenticatedLimits(t *testing.T) {
	addr := startRemoteServer(t, nil)
	var conns []*rawConn
	for range maxUnauthenticatedPerIP {
		c := dialRaw(t, addr)
		if c.call("echo", "1") == "" { // also waits for the session to start
			t.Fatal("a session within the limit was closed")
		}
		conns = append(conns, c)
	}
	if dialRaw(t, addr).call("echo", "1") != "" {
		t.Fatal("a session over the per-address limit was served")
	}

	// Authorizing frees the slot.
	if r := conns[0].call("auth", "null"); !strings.Contains(r, `"result":true`) {
		t.Fatalf("auth: %q", r)
	}
	if dialRaw(t, addr).call("echo", "1") == "" {
		t.Fatal("no session after one authorized")
	}

	// A long line: fine once authorized, not before.
	long := `"` + strings.Repeat("x", 2*maxUnauthenticatedLine) + `"`
	if r := conns[0].call("echo", long); !strings.Contains(r, long) {
		t.Fatalf("authorized long line: %.100q", r)
	}
	if r := conns[1].call("echo", long); r != "" {
		t.Fatalf("unauthenticated long line was answered: %.100q", r)
	}
}

// TestUnauthenticatedTotal: the limit on unauthenticated sessions in all
// holds even when each address is under its own limit.
func TestUnauthenticatedTotal(t *testing.T) {
	addr := startRemoteServer(t, func(s *Server) { s.unauthMax, s.unauthMaxPerIP = 2, 100 })
	for range 2 {
		if dialRaw(t, addr).call("echo", "1") == "" {
			t.Fatal("a session within the limit was closed")
		}
	}
	if dialRaw(t, addr).call("echo", "1") != "" {
		t.Fatal("a session over the total limit was served")
	}
}

// TestUnauthenticatedTimeout: a session that doesn't authenticate in time
// is closed and its slot freed; one that does is kept.
func TestUnauthenticatedTimeout(t *testing.T) {
	const timeout = 100 * time.Millisecond
	var srv *Server
	addr := startRemoteServer(t, func(s *Server) { srv, s.unauthMaxPerIP, s.unauthTimeout = s, 1, timeout })
	idle := dialRaw(t, addr)
	if idle.call("echo", "1") == "" {
		t.Fatal("a new session was closed")
	}
	if dialRaw(t, addr).call("echo", "1") != "" {
		t.Fatal("a session over the limit was served")
	}
	_ = idle.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := idle.rd.ReadString('\n'); err == nil {
		t.Fatal("got a message instead of the session closing")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the unauthenticated session wasn't closed")
	}

	// Its slot is free again once the session has wound down, which comes
	// after the close we just saw (a slow login it started still counts);
	// a session that authorizes outlives the timeout.
	deadline := time.Now().Add(5 * time.Second)
	for {
		srv.unauthMu.Lock()
		n := srv.unauthTotal
		srv.unauthMu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d unauthenticated sessions still counted", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	authed := dialRaw(t, addr)
	if r := authed.call("auth", "null"); !strings.Contains(r, `"result":true`) {
		t.Fatalf("auth: %q", r)
	}
	time.Sleep(3 * timeout)
	if r := authed.call("echo", "1"); !strings.Contains(r, `"result":1`) {
		t.Fatalf("the authorized session after the timeout: %q", r)
	}
}
