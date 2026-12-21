// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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
		args = []string{"status"}
	}
	logf := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		user := fs.String("user", "", "the account that may control the service (default: you)")
		session := fs.Bool("session-user", false, "let the user signed in to this Windows session control it "+
			"(for installers elevated with another account's password)")
		daemon := fs.String("daemon", "", "the relviad.exe to run (default: the one next to relvia.exe)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("usage: relvia service install [--user NAME | --session-user] [--daemon PATH]")
		}
		if *user != "" && *session {
			return errors.New("give --user or --session-user, not both")
		}
		exe := *daemon
		if exe == "" {
			self, err := os.Executable()
			if err != nil {
				return err
			}
			exe = filepath.Join(filepath.Dir(self), "relviad.exe")
		}
		if _, err := os.Stat(exe); err != nil {
			return fmt.Errorf("the daemon to run as the service: %w (give it with --daemon)", err)
		}
		return winsvc.Install(winsvc.InstallOptions{Exe: exe, User: *user, SessionUser: *session}, logf)
	case "uninstall":
		if len(args) != 1 {
			return errors.New("usage: relvia service uninstall")
		}
		return winsvc.Uninstall(logf)
	case "start", "stop":
		if len(args) != 1 {
			return fmt.Errorf("usage: relvia service %s", args[0])
		}
		if args[0] == "start" {
			return winsvc.Start()
		}
		return winsvc.Stop()
	case "status":
		if len(args) != 1 {
			return errors.New("usage: relvia service status")
		}
		st, err := winsvc.Status()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "The %s service is installed and %s.\n", winsvc.Name, st)
		return nil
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
