// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fuzzConn is a net.Conn that reads a fixed input and records what is
// written.
type fuzzConn struct {
	in  io.Reader
	mu  sync.Mutex
	out bytes.Buffer
}

func (c *fuzzConn) Read(b []byte) (int, error) { return c.in.Read(b) }
func (c *fuzzConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.Write(b)
}
func (c *fuzzConn) Close() error                     { return nil }
func (c *fuzzConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *fuzzConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *fuzzConn) SetDeadline(time.Time) error      { return nil }
func (c *fuzzConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fuzzConn) SetWriteDeadline(time.Time) error { return nil }

// FuzzServeConn sends arbitrary bytes to the JSON-RPC server as a remote
// client that hasn't logged in, as anyone who can reach the remote
// control port can. Every reply must be a JSON-RPC 2.0 message, and
// methods that need a login must not run.
func FuzzServeConn(f *testing.F) {
	for _, s := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":"x","method":"secret","params":{"a":1}}`,
		`{"jsonrpc":"2.0","method":"ping"}` + "\n" + `[{"jsonrpc":"2.0","id":2,"method":"ping"}]`,
		`{"jsonrpc":"1.0","id":null,"method":""}`,
		`{"id":{"nested":[1,2]},"jsonrpc":"2.0","method":"ping","params":[1,"a",null]}`,
		"\x00\xff{\n\n}",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		s := NewServer(slog.New(slog.NewTextHandler(io.Discard, nil)))
		var secretRan atomic.Bool
		s.RegisterPublic("ping", func(_ context.Context, _ *Session, p json.RawMessage) (any, error) {
			return p, nil
		})
		s.Register("secret", func(context.Context, *Session, json.RawMessage) (any, error) {
			secretRan.Store(true)
			return true, nil
		})
		conn := &fuzzConn{in: bytes.NewReader(data)}
		s.serveConn(context.Background(), conn, ServeOptions{Remote: true})
		if secretRan.Load() {
			t.Fatal("a method that needs a login ran for a remote client that hadn't logged in")
		}
		sc := bufio.NewScanner(bytes.NewReader(conn.out.Bytes()))
		sc.Buffer(nil, MaxMessageSize+1024)
		for sc.Scan() {
			var msg message
			if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
				t.Fatalf("bad reply %q: %v", sc.Bytes(), err)
			}
			if msg.Result == nil && msg.Error == nil {
				t.Fatalf("reply with neither result nor error: %q", sc.Bytes())
			}
		}
	})
}
