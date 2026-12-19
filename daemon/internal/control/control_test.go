// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testEndpoint(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		return `\\.\pipe\relvia-test-` + hex.EncodeToString(b)
	}
	return filepath.Join(t.TempDir(), "d.sock")
}

// startServer runs a server with a few test methods and returns a connected
// client plus the server (for broadcasting).
func startServer(t *testing.T) (*Server, *Client, string) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewServer(log)
	srv.Register("test.echo", func(_ context.Context, _ *Session, p json.RawMessage) (any, error) {
		var v any
		if len(p) > 0 {
			if err := json.Unmarshal(p, &v); err != nil {
				return nil, InvalidParams("bad params: %v", err)
			}
		}
		return v, nil
	})
	srv.Register("test.fail", func(context.Context, *Session, json.RawMessage) (any, error) {
		return nil, errors.New("boom")
	})
	srv.Register("test.panic", func(context.Context, *Session, json.RawMessage) (any, error) {
		panic("oops")
	})
	srv.Register("test.nil", func(context.Context, *Session, json.RawMessage) (any, error) {
		return nil, nil
	})
	srv.Register("test.big", func(context.Context, *Session, json.RawMessage) (any, error) {
		return strings.Repeat("x", MaxMessageSize), nil
	})
	srv.Register("subscribe", func(_ context.Context, s *Session, p json.RawMessage) (any, error) {
		var req struct{ Topics []string }
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, InvalidParams("%v", err)
		}
		return s.Subscribe(req.Topics), nil
	})

	endpoint := testEndpoint(t)
	l, err := ListenLocal(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, l, ServeOptions{}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
		srv.Wait()
	})

	c := dial(t, endpoint)
	return srv, c, endpoint
}

func dial(t *testing.T, endpoint string) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func ctx5(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCallRoundTrip(t *testing.T) {
	_, c, _ := startServer(t)
	var got map[string]any
	if err := c.Call(ctx5(t), "test.echo", map[string]any{"a": "b"}, &got); err != nil {
		t.Fatal(err)
	}
	if got["a"] != "b" {
		t.Fatalf("got %v", got)
	}
	// A nil result is still a successful response.
	if err := c.Call(ctx5(t), "test.nil", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestErrors(t *testing.T) {
	_, c, _ := startServer(t)
	cases := []struct {
		method string
		params any
		code   int
	}{
		{"no.such", nil, CodeMethodNotFound},
		{"test.fail", nil, CodeInternalError},
		{"test.panic", nil, CodeInternalError},
		{"subscribe", "not an object", CodeInvalidParams},
	}
	for _, tc := range cases {
		err := c.Call(ctx5(t), tc.method, tc.params, nil)
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != tc.code {
			t.Errorf("%s: got %v, want code %d", tc.method, err, tc.code)
		}
	}
	// The session survives handler panics.
	if err := c.Call(ctx5(t), "test.nil", nil, nil); err != nil {
		t.Fatalf("session broken after errors: %v", err)
	}
}

// TestResultTooLarge: a result over MaxMessageSize, which the client would
// refuse, becomes an error, and the session carries on.
func TestResultTooLarge(t *testing.T) {
	srv, c, _ := startServer(t)
	var rpcErr *Error
	if err := c.Call(ctx5(t), "test.big", nil, nil); !errors.As(err, &rpcErr) || rpcErr.Code != CodeInternalError {
		t.Fatalf("got %v", err)
	}
	if err := c.Call(ctx5(t), "subscribe", map[string]any{"topics": []string{"t"}}, nil); err != nil {
		t.Fatalf("session broken: %v", err)
	}
	// An oversized notification isn't sent; the next one is.
	got := make(chan string, 2)
	c.OnNotification(func(method string, _ json.RawMessage) { got <- method })
	srv.Broadcast("t.big", strings.Repeat("x", MaxMessageSize))
	srv.Broadcast("t.small", 1)
	select {
	case m := <-got:
		if m != "t.small" {
			t.Fatalf("got %s", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
	}
}

func TestConcurrentCalls(t *testing.T) {
	_, c, _ := startServer(t)
	errs := make(chan error, 100)
	for i := range 100 {
		go func() {
			var got float64
			err := c.Call(ctx5(t), "test.echo", i, &got)
			if err == nil && int(got) != i {
				err = errors.New("mismatched response")
			}
			errs <- err
		}()
	}
	for range 100 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestMalformedInput(t *testing.T) {
	_, _, endpoint := startServer(t)
	conn, err := DialLocal(ctx5(t), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("this is not json\n[1,2]\n{\"jsonrpc\":\"1.0\",\"id\":7,\"method\":\"x\"}\n")); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(conn)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	want := []int{CodeParseError, CodeInvalidRequest, CodeInvalidRequest}
	for i, code := range want {
		var m message
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("response %d: %v", i, err)
		}
		if m.Error == nil || m.Error.Code != code {
			t.Fatalf("response %d: got %+v, want code %d", i, m.Error, code)
		}
	}
}

func TestNotifications(t *testing.T) {
	srv, c, endpoint := startServer(t)
	other := dial(t, endpoint) // not subscribed

	got := make(chan string, 10)
	c.OnNotification(func(method string, _ json.RawMessage) { got <- method })
	otherGot := make(chan string, 10)
	other.OnNotification(func(method string, _ json.RawMessage) { otherGot <- method })

	if err := c.Call(ctx5(t), "subscribe", map[string]any{"topics": []string{"download"}}, nil); err != nil {
		t.Fatal(err)
	}
	srv.Broadcast("friend.status", map[string]any{}) // not subscribed to "friend"
	srv.Broadcast("download.progress", map[string]any{"pct": 50})

	select {
	case m := <-got:
		if m != "download.progress" {
			t.Fatalf("got %q, want download.progress", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("notification not delivered")
	}
	// Round-trip a call to make sure nothing else is in flight, then check
	// that unsubscribed topics/sessions received nothing.
	if err := c.Call(ctx5(t), "test.nil", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := other.Call(ctx5(t), "test.nil", nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		t.Fatalf("unexpected notification %q", m)
	case m := <-otherGot:
		t.Fatalf("unsubscribed session got %q", m)
	default:
	}
}

// TestDroppedNotifications: a client that stops reading misses
// notifications once its queue is full, and gets daemon.eventsDropped
// naming their topics after it has read the rest.
func TestDroppedNotifications(t *testing.T) {
	srv, c, _ := startServer(t)
	if err := c.Call(ctx5(t), "subscribe", map[string]any{"topics": []string{"download", "friend"}}, nil); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	type note struct {
		method string
		params json.RawMessage
	}
	got := make(chan note, 100_000)
	c.OnNotification(func(m string, p json.RawMessage) {
		<-release // stops reading until released
		got <- note{m, p}
	})
	// Far more than the queue and the OS buffers hold.
	const sent = 5000
	pad := strings.Repeat("x", 1000)
	for i := range sent {
		srv.Broadcast("download.state", map[string]any{"i": i, "pad": pad})
	}
	srv.Broadcast("friend.status", map[string]any{})
	close(release)

	n := 0
	for {
		select {
		case x := <-got:
			if x.method != EventsDroppedMethod {
				n++
				continue
			}
			var ev EventsDropped
			if err := json.Unmarshal(x.params, &ev); err != nil {
				t.Fatal(err)
			}
			if strings.Join(ev.Topics, ",") != "download,friend" {
				t.Fatalf("dropped topics %v", ev.Topics)
			}
			if n == 0 || n >= sent {
				t.Fatalf("%d of %d notifications before the report", n, sent)
			}
			// Then it's back to normal, without another report.
			srv.Broadcast("download.progress", map[string]any{})
			select {
			case x := <-got:
				if x.method != "download.progress" {
					t.Fatalf("got %s", x.method)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no notification after the report")
			}
			return
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s after %d notifications", EventsDroppedMethod, n)
		}
	}
}

func TestServerShutdownClosesClients(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewServer(log)
	endpoint := testEndpoint(t)
	l, err := ListenLocal(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, l, ServeOptions{}) }()

	c := dial(t, endpoint)
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	srv.Wait()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("client not disconnected on shutdown")
	}
	if err := c.Call(ctx5(t), "x", nil, nil); err == nil {
		t.Fatal("call on closed connection succeeded")
	}
}

func TestSanitizeTag(t *testing.T) {
	// These vectors are shared with the GUI's endpoint test; keep in sync.
	for in, want := range map[string]string{
		"Drakia":     "drakia",
		"":           "user",
		"a.b-c_d":    "a.b-c_d",
		"John Smith": "john_smith-ef61a579",
		"ユーザー":       "____-11f06de5",
		"Ünïcode":    "_n_code-00b24be8",
		"😀x":         "_x-10f5e9cd",
	} {
		if got := sanitizeTag(in); got != want {
			t.Errorf("sanitizeTag(%q) = %q, want %q", in, got, want)
		}
	}
}
