// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package control

import (
	"context"
	"errors"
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

// TestPipeServerCheckService: a client accepts the service's pipe from the
// service, and any pipe from itself, but no other pipe from the service.
func TestPipeServerCheckService(t *testing.T) {
	service, err := windows.StringToSid(winsvc.ServiceSID(winsvc.Name))
	if err != nil {
		t.Fatal(err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		endpoint    string
		wantService bool
	}{
		{winsvc.Endpoint, true},
		{`\\.\PIPE\Relvia`, true},
		{`\\.\pipe\relvia-someone`, false},
	} {
		got, err := allowedServers(tc.endpoint)
		if err != nil {
			t.Fatal(err)
		}
		hasService, hasUs := false, false
		for _, s := range got {
			hasService = hasService || s.Equals(service)
			hasUs = hasUs || s.Equals(u.User.Sid)
		}
		if hasService != tc.wantService || !hasUs {
			t.Errorf("%s: accepts the service %v (want %v), us %v", tc.endpoint, hasService, tc.wantService, hasUs)
		}
	}

	// The check takes any of several users.
	endpoint := testEndpoint(t)
	l, err := ListenLocal(endpoint)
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
	if err := checkPipeServer(raw, service, u.User.Sid); err != nil {
		t.Fatalf("our own server, with the service also allowed: %v", err)
	}
	if err := checkPipeServer(raw, service); !errors.Is(err, errPipeImpostor) {
		t.Fatalf("only the service allowed: got %v, want errPipeImpostor", err)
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
