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

const serviceUsage = `Usage: relviad service run

Runs the daemon as the Windows service. The service manager starts it so;
from a console it runs in the foreground, for trying it out. Install and
manage the service with the relvia command: see "relvia help".
`

func serviceCommand(args []string) error {
	if len(args) == 1 && args[0] == "run" {
		return serviceRun()
	}
	fmt.Fprint(os.Stderr, serviceUsage)
	return flag.ErrHelp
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
		return fmt.Errorf("%s doesn't exist: install the service with \"relvia service install\"", home)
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
