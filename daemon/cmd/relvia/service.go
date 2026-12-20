// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"runtime"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
)

// serviceEndpoint is the Windows service's pipe, tried when no daemon of
// our own runs (tests replace it).
var serviceEndpoint = winsvc.Endpoint

// serviceDeniedError: the Windows service runs, but its group doesn't
// include us.
type serviceDeniedError struct{ user string }

func (e *serviceDeniedError) Error() string {
	return fmt.Sprintf("the Relvia service runs on this computer, but you may not control it: an administrator "+
		"can let you with \"relvia service allow-user %s\" (or by adding you to the local group %q), "+
		"and then you sign out and in again", e.user, winsvc.Group)
}

// dialFallback connects to endpoint or, when nothing listens there and
// fallback is set, to the Windows service. It returns the endpoint used.
func dialFallback(ctx context.Context, endpoint string, fallback bool) (*control.Client, string, error) {
	c, err := control.Dial(ctx, endpoint)
	if err == nil || !fallback || !errors.Is(err, fs.ErrNotExist) {
		return c, endpoint, err
	}
	sc, serr := control.Dial(ctx, serviceEndpoint)
	switch {
	case serr == nil:
		return sc, serviceEndpoint, nil
	case errors.Is(serr, fs.ErrPermission):
		user, uerr := winsvc.CurrentUser()
		if uerr != nil {
			user = "YOUR-NAME"
		}
		return nil, serviceEndpoint, &serviceDeniedError{user}
	case errors.Is(serr, fs.ErrNotExist):
		return nil, endpoint, err // neither runs: report ours
	}
	return nil, serviceEndpoint, serr
}

func cmdService(args []string, out io.Writer) error {
	if runtime.GOOS != "windows" {
		return winsvc.ErrUnsupported
	}
	if len(args) == 0 {
		args = []string{"users"}
	}
	switch args[0] {
	case "users":
		if len(args) != 1 {
			return errors.New("usage: relvia service users")
		}
		members, err := winsvc.Members()
		if err != nil {
			return err
		}
		if len(members) == 0 {
			fmt.Fprintln(out, "Nobody may control the service.")
		}
		for _, m := range members {
			fmt.Fprintln(out, m)
		}
		return nil
	case "allow-user":
		if len(args) != 2 {
			return errors.New("usage: relvia service allow-user NAME")
		}
		name, err := winsvc.AllowUser(args[1])
		if winsvc.IsAlreadyMember(err) {
			fmt.Fprintf(out, "%s may already control the service.\n", name)
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s may now control the service, once they sign out and in again.\n", name)
		return nil
	case "deny-user":
		if len(args) != 2 {
			return errors.New("usage: relvia service deny-user NAME")
		}
		name, err := winsvc.DenyUser(args[1])
		if winsvc.IsNotMember(err) {
			fmt.Fprintf(out, "%s may not control the service.\n", name)
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s may no longer control the service. Connections they have open stay open until they "+
			"sign out or the service restarts.\n", name)
		return nil
	}
	return fmt.Errorf("unknown service command %q (see relvia help)", args[0])
}
