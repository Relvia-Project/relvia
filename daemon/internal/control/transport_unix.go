// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package control

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// ListenLocal creates the control Unix socket, readable and writable only by
// the current user. The caller must hold the single-instance lock: any
// existing socket file is assumed stale and removed.
func ListenLocal(endpoint string) (net.Listener, error) {
	dir := filepath.Dir(endpoint)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create socket dir: %w", err)
	}
	if err := checkSocketDir(dir); err != nil {
		return nil, err
	}
	if err := os.Remove(endpoint); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove stale socket: %w", err)
	}
	l, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", endpoint, err)
	}
	if err := os.Chmod(endpoint, 0o600); err != nil {
		l.Close()
		return nil, fmt.Errorf("secure socket: %w", err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(true)
	return l, nil
}

// checkSocketDir makes sure the socket's directory is a real directory owned
// by us and not accessible to others. A directory in a shared location such
// as /tmp could have been pre-created by another user.
func checkSocketDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("stat socket dir: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("socket dir %s is not a directory", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("socket dir %s is owned by another user", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("secure socket dir: %w", err)
		}
	}
	return nil
}

// ListenShared is only available on Windows, for the service's pipe.
func ListenShared(endpoint, group string) (net.Listener, error) {
	return nil, errors.New("a shared control endpoint is only available on Windows")
}

// PeerUser is only available on Windows, where a shared daemon logs who
// connects.
func PeerUser(conn net.Conn) (string, error) {
	return "", errors.New("not available on this platform")
}

// DialLocal connects to the control Unix socket.
func DialLocal(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", endpoint)
}
