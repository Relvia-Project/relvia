// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
)

// TestPipeNameTaken: the daemon doesn't share a pipe name that another
// process created first.
func TestPipeNameTaken(t *testing.T) {
	endpoint := testEndpoint(t)
	l, err := ListenLocal(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l2, err := ListenLocal(endpoint)
	if err == nil {
		l2.Close()
		t.Fatal("listened on a pipe name already in use")
	}
	if !strings.Contains(err.Error(), "already uses this name") {
		t.Fatalf("error doesn't say the name is taken: %v", err)
	}
}

// TestPipeServerCheck: a client accepts a pipe served by its own user and
// refuses one served by another.
func TestPipeServerCheck(t *testing.T) {
	endpoint := testEndpoint(t)
	l, err := ListenLocal(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()

	conn, err := DialLocal(context.Background(), endpoint)
	if err != nil {
		t.Fatalf("our own server refused: %v", err)
	}
	conn.Close()

	// The same check, expecting another user (SYSTEM): refused.
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	var raw net.Conn
	if raw, err = winio.DialPipe(endpoint, nil); err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err := checkPipeServer(raw, system); !errors.Is(err, errPipeImpostor) {
		t.Fatalf("a server of another user: got %v, want errPipeImpostor", err)
	}
}

// TestSharedPipeACL: the service's pipe grants the service (here, our
// user), SYSTEM and the group, and denies network logons.
func TestSharedPipeACL(t *testing.T) {
	const users = "S-1-5-32-545" // BUILTIN\Users, standing in for "Relvia Users"
	endpoint := testEndpoint(t)
	l, err := ListenShared(endpoint, users)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if c, err := l.Accept(); err == nil {
			c.Close()
		}
	}()
	raw, err := winio.DialPipe(endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(raw.(interface{ Fd() uintptr }).Fd()),
		windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// Round-trip the expected value too: Windows writes some SIDs as
	// aliases (BU, LA).
	want, err := windows.SecurityDescriptorFromString(
		"D:P(D;;FA;;;NU)(A;;FA;;;" + u.User.Sid.String() + ")(A;;FA;;;SY)(A;;FA;;;" + users + ")")
	if err != nil {
		t.Fatal(err)
	}
	if got := sd.String(); got != want.String() {
		t.Fatalf("pipe DACL %s, want %s", got, want)
	}

	if _, err := ListenShared(testEndpoint(t), "Relvia Users"); err == nil {
		t.Fatal("accepted a group name instead of a SID")
	}
}

// TestPipeOwnerCheck: the service's pipe is owned by the service (here, our
// user), which is how clients that can't read its token recognise it; a
// pipe owned by anyone else is refused. Only the service's own pipe name
// gets that check.
func TestPipeOwnerCheck(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		want     bool
	}{
		{winsvc.Endpoint, true},
		{`\\.\PIPE\Relvia`, true},
		{"relvia", true},
		{`\\.\pipe\relvia-someone`, false},
	} {
		if got := isServiceEndpoint(tc.endpoint); got != tc.want {
			t.Errorf("isServiceEndpoint(%s) = %v, want %v", tc.endpoint, got, tc.want)
		}
	}

	endpoint := testEndpoint(t)
	l, err := ListenShared(endpoint, "S-1-5-32-545")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if c, err := l.Accept(); err == nil {
			defer c.Close()
		}
	}()
	raw, err := winio.DialPipe(endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPipeOwner(raw, u.User.Sid); err != nil {
		t.Fatalf("a shared pipe isn't owned by its server: %v", err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPipeOwner(raw, system); !errors.Is(err, errPipeImpostor) {
		t.Fatalf("owner check for another user: got %v, want errPipeImpostor", err)
	}
}

// TestPeerUser: a shared server learns which user connected.
func TestPeerUser(t *testing.T) {
	endpoint := testEndpoint(t)
	l, err := ListenShared(endpoint, "S-1-5-32-545")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	type result struct {
		user string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			got <- result{err: err}
			return
		}
		defer c.Close()
		b := make([]byte, 1)
		if _, err := c.Read(b); err != nil {
			got <- result{err: err}
			return
		}
		user, err := PeerUser(c)
		got <- result{user, err}
	}()
	conn, err := DialLocal(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.err != nil {
		t.Fatal(r.err)
	}
	u, _ := windows.GetCurrentProcessToken().GetTokenUser()
	name, domain, _, err := u.User.Sid.LookupAccount("")
	if err != nil {
		t.Fatal(err)
	}
	if want := domain + `\` + name; !strings.EqualFold(r.user, want) {
		t.Fatalf("PeerUser = %q, want %q", r.user, want)
	}
}

// TestSharedSessionLogger: a session on the shared pipe adds its user to
// its logger after the first message, while the writer runs. Under -race
// this caught the writer reading the logger variable the read loop
// reassigned.
func TestSharedSessionLogger(t *testing.T) {
	srv := NewServer(slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.Register("test.echo", func(_ context.Context, _ *Session, p json.RawMessage) (any, error) {
		return p, nil
	})
	endpoint := testEndpoint(t)
	l, err := ListenShared(endpoint, "S-1-5-32-545")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, l, ServeOptions{Shared: true}) }()
	defer func() {
		cancel()
		<-served
	}()

	for i := range 3 {
		conn, err := DialLocal(context.Background(), endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"test.echo","params":1}` + "\n")); err != nil {
			t.Fatal(err)
		}
		reply, err := bufio.NewReader(conn).ReadString('\n')
		conn.Close()
		if err != nil || !strings.Contains(reply, `"result":1`) {
			t.Fatalf("session %d: reply %q, %v", i, reply, err)
		}
	}
}
