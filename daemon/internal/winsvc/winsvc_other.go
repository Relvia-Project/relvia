// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package winsvc

import "context"

// IsService is always false outside Windows.
func IsService() (bool, error) { return false, nil }

// Everything else is only available on Windows.
func CurrentUser() (string, error)                       { return "", ErrUnsupported }
func GroupSID() (string, error)                          { return "", ErrUnsupported }
func Home() (string, error)                              { return "", ErrUnsupported }
func DownloadDir(home string) string                     { return home }
func Run(func(ctx context.Context) error) error          { return ErrUnsupported }
func Install(InstallOptions, func(string, ...any)) error { return ErrUnsupported }
func Uninstall(func(string, ...any)) error               { return ErrUnsupported }
func AllowUser(string) (string, error)                   { return "", ErrUnsupported }
func DenyUser(string) (string, error)                    { return "", ErrUnsupported }
func Members() ([]string, error)                         { return nil, ErrUnsupported }
func IsAlreadyMember(error) bool                         { return false }
func IsNotMember(error) bool                             { return false }
func Start() error                                       { return ErrUnsupported }
func Stop() error                                        { return ErrUnsupported }
func Status() (string, error)                            { return "", ErrUnsupported }

// ErrNotInstalled is returned by Status when there is no service.
var ErrNotInstalled = ErrUnsupported

// InstallOptions configure Install.
type InstallOptions struct {
	Exe         string
	User        string
	SessionUser bool
}
