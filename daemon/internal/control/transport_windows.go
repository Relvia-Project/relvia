// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// ListenLocal creates the control named pipe. Its ACL grants access only to
// the current user and SYSTEM, and denies network logons so the pipe can't
// be reached over SMB.
func ListenLocal(endpoint string) (net.Listener, error) {
	endpoint = pipePath(endpoint)
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	sddl := fmt.Sprintf("D:P(D;;GA;;;NU)(A;;GA;;;%s)(A;;GA;;;SY)", sid)
	// winio creates the first instance with FILE_CREATE: if another
	// process already has the name, this fails rather than sharing it.
	l, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    64 << 10,
		OutputBufferSize:   64 << 10,
	})
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, fmt.Errorf("listen on %s: another program already uses this name (is the daemon already running?): %w", endpoint, err)
		}
		return nil, fmt.Errorf("listen on %s: %w", endpoint, err)
	}
	return l, nil
}

// errPipeImpostor means the control pipe is served by another user's
// process, which could have created the name before the daemon.
var errPipeImpostor = errors.New("the control pipe is served by another user's program, not your daemon")

// DialLocal connects to the control named pipe, and checks that the
// process serving it runs as the current user.
func DialLocal(ctx context.Context, endpoint string) (net.Conn, error) {
	conn, err := winio.DialPipeContext(ctx, pipePath(endpoint))
	if err != nil {
		return nil, err
	}
	want, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err == nil {
		err = checkPipeServer(conn, want.User.Sid)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// checkPipeServer returns an error unless the process at the server end of
// the pipe runs as the user want.
func checkPipeServer(conn net.Conn, want *windows.SID) error {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return fmt.Errorf("control pipe: no handle to check the server with")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return fmt.Errorf("control pipe: find the server process: %w", err)
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		// Not even allowed to look at it: not ours.
		return fmt.Errorf("%w (process %d: %v)", errPipeImpostor, pid, err)
	}
	defer windows.CloseHandle(proc)
	var tok windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("%w (process %d: %v)", errPipeImpostor, pid, err)
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("control pipe: the server's user: %w", err)
	}
	if !u.User.Sid.Equals(want) {
		return fmt.Errorf("%w (process %d runs as %s)", errPipeImpostor, pid, u.User.Sid)
	}
	return nil
}

// pipePath accepts either a full pipe path (\\.\pipe\name) or a bare name,
// as Qt's QLocalSocket uses, and returns the full path.
func pipePath(endpoint string) string {
	if strings.HasPrefix(endpoint, `\\`) {
		return endpoint
	}
	return `\\.\pipe\` + endpoint
}

func currentUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get current user SID: %w", err)
	}
	return u.User.Sid.String(), nil
}
