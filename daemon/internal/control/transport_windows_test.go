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
