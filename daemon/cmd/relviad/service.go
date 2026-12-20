// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
)

const serviceUsage = `Usage: relviad service <command>

Runs the daemon as a Windows service, shared by the members of the local
group "Relvia Users" (install and uninstall need administrator rights):

  install [--user NAME]  install and start the service; only NAME (by
                         default, you) may control it
  uninstall              stop and remove the service and the group; the
                         data folder, with the identity, is kept
  run                    the service itself (started by the service
                         manager; from a console it runs in the foreground)

Let more users control it with "relvia service allow-user NAME".
`

func serviceCommand(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, serviceUsage)
		return flag.ErrHelp
	}
	logf := func(format string, args ...any) { fmt.Printf(format+"\n", args...) }
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		user := fs.String("user", "", "the account that may control the service (default: you)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return winsvc.Install(winsvc.InstallOptions{User: *user}, logf)
	case "uninstall":
		return winsvc.Uninstall(logf)
	case "run":
		return serviceRun()
	case "help", "-h", "--help":
		fmt.Print(serviceUsage)
		return nil
	}
	return fmt.Errorf("unknown service command %q (see relviad service help)", args[0])
}

// serviceRun runs the daemon as the service: in its home under
// %ProgramData%, on the service's pipe, open to the service's group.
func serviceRun() error {
	home, err := winsvc.Home()
	if err != nil {
		return err
	}
	// Install creates both, the folder secured. Without them, stop before
	// anything is written: a folder created here would inherit
	// ProgramData's permissions, which let every user read it.
	if _, err := winsvc.GroupSID(); err != nil {
		return err
	}
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s doesn't exist: install the service with \"relviad service install\"", home)
	}
	a := daemonArgs{home: home, endpoint: winsvc.Endpoint, service: true, quiet: true}
	isService, err := winsvc.IsService()
	if err != nil {
		return err
	}
	if !isService {
		// From a console, for trying it out: as the current user, which
		// clients accept on the service's pipe too.
		a.quiet = false
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runDaemon(ctx, a)
	}
	return winsvc.Run(func(ctx context.Context) error { return runDaemon(ctx, a) })
}
