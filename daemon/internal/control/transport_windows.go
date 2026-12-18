// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package control

import (
	"context"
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
	l, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    64 << 10,
		OutputBufferSize:   64 << 10,
	})
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", endpoint, err)
	}
	return l, nil
}

// DialLocal connects to the control named pipe.
func DialLocal(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, pipePath(endpoint))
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
