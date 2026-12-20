// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
)

// ListenLocal creates the control named pipe. Its ACL grants access only to
// the current user and SYSTEM, and denies network logons so the pipe can't
// be reached over SMB.
func ListenLocal(endpoint string) (net.Listener, error) {
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	return listenPipe(endpoint, fmt.Sprintf("D:P(D;;GA;;;NU)(A;;GA;;;%s)(A;;GA;;;SY)", sid))
}

// ListenShared creates the control pipe of the Windows service (PLAN.md
// §2b). Besides the current user (the service) and SYSTEM, it grants
// access to the members of the local group with the SID group.
func ListenShared(endpoint, group string) (net.Listener, error) {
	if _, err := windows.StringToSid(group); err != nil {
		return nil, fmt.Errorf("group SID %q: %w", group, err)
	}
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	return listenPipe(endpoint, fmt.Sprintf("D:P(D;;GA;;;NU)(A;;GA;;;%s)(A;;GA;;;SY)(A;;GA;;;%s)", sid, group))
}

func listenPipe(endpoint, sddl string) (net.Listener, error) {
	endpoint = pipePath(endpoint)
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
// process serving it runs as the current user or, on the service's pipe,
// as the service. The server may identify us (not act as us): a shared
// daemon logs who connects.
func DialLocal(ctx context.Context, endpoint string) (net.Conn, error) {
	endpoint = pipePath(endpoint)
	conn, err := winio.DialPipeAccessImpLevel(ctx, endpoint, windows.GENERIC_READ|windows.GENERIC_WRITE,
		winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, err
	}
	want, err := allowedServers(endpoint)
	if err == nil {
		err = checkPipeServer(conn, want...)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// allowedServers returns the users a client accepts as the server of
// endpoint: itself and, for the service's pipe, the service. Only the
// service manager can run a process as the service.
func allowedServers(endpoint string) ([]*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	want := []*windows.SID{u.User.Sid}
	if strings.EqualFold(endpoint, winsvc.Endpoint) {
		sid, err := windows.StringToSid(winsvc.ServiceSID(winsvc.Name))
		if err != nil {
			return nil, err
		}
		want = append(want, sid)
	}
	return want, nil
}

// checkPipeServer returns an error unless the process at the server end of
// the pipe runs as one of the users want.
func checkPipeServer(conn net.Conn, want ...*windows.SID) error {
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
	for _, w := range want {
		if u.User.Sid.Equals(w) {
			return nil
		}
	}
	return fmt.Errorf("%w (process %d runs as %s)", errPipeImpostor, pid, u.User.Sid)
}

var procImpersonateNamedPipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// PeerUser returns DOMAIN\name of the user at the client end of a pipe
// accepted from ListenLocal or ListenShared.
func PeerUser(conn net.Conn) (string, error) {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return "", errors.New("not a pipe")
	}
	// Impersonation applies to the OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, err := procImpersonateNamedPipeClient.Call(f.Fd()); r == 0 {
		return "", fmt.Errorf("identify the client: %w", err)
	}
	var tok windows.Token
	err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &tok)
	if rerr := windows.RevertToSelf(); rerr != nil {
		// Carrying on as the client would be worse than stopping.
		panic(fmt.Sprintf("control: RevertToSelf: %v", rerr))
	}
	if err != nil {
		return "", fmt.Errorf("the client's token: %w", err)
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	name, domain, _, err := u.User.Sid.LookupAccount("")
	if err != nil {
		return u.User.Sid.String(), nil
	}
	return domain + `\` + name, nil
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
