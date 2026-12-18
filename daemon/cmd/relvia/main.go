// SPDX-License-Identifier: GPL-3.0-or-later

// Command relvia controls a running relviad from the command line.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/api"
	"git.drakia.xyz/Relvia/slop/daemon/internal/buildinfo"
	"git.drakia.xyz/Relvia/slop/daemon/internal/config"
	"git.drakia.xyz/Relvia/slop/daemon/internal/control"
)

const usage = `Usage: relvia [global flags] <command> [command flags]

Commands:
  status                        show daemon status (--json for machine-readable output)
  shutdown                      stop the daemon
  pair                          create a one-time code to pair a remote GUI
  remote status                 show the remote control listener
  remote enable [--listen ADDR] allow remote control (default :47531)
  remote disable                stop allowing remote control
  controllers list              list paired GUIs
  controllers revoke ID         unpair a GUI and disconnect it
  controllers rename ID NAME    rename a paired GUI
  version                       print the CLI version

Global flags:
`

type globals struct {
	home     string
	endpoint string
	timeout  time.Duration
}

func main() {
	err := run(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "relvia:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	var g globals
	fs := flag.NewFlagSet("relvia", flag.ContinueOnError)
	fs.StringVar(&g.home, "home", "", "daemon data directory (overrides "+config.HomeEnv+")")
	fs.StringVar(&g.endpoint, "endpoint", "", "local control endpoint (default: derived like relviad does)")
	fs.DurationVar(&g.timeout, "timeout", 10*time.Second, "request timeout")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return flag.ErrHelp
	}

	cmd, rest := fs.Arg(0), fs.Args()[1:]
	switch cmd {
	case "status":
		return cmdStatus(g, rest, out)
	case "shutdown":
		return cmdShutdown(g, out)
	case "pair":
		return cmdPair(g, out)
	case "remote":
		return cmdRemote(g, rest, out)
	case "controllers":
		return cmdControllers(g, rest, out)
	case "version":
		fmt.Fprintln(out, "relvia", buildinfo.Version)
		return nil
	case "help":
		fs.SetOutput(out)
		fs.Usage()
		return nil
	}
	return fmt.Errorf("unknown command %q (see relvia help)", cmd)
}

func connect(g globals) (*control.Client, context.Context, context.CancelFunc, error) {
	ep := g.endpoint
	if ep == "" {
		paths, err := config.ResolvePaths(g.home)
		if err != nil {
			return nil, nil, nil, err
		}
		// Honour an endpoint set in the daemon's config file.
		if cfg, err := config.Load(paths.ConfigFile(), nil); err == nil && cfg.Control.Endpoint != "" {
			ep = cfg.Control.Endpoint
		} else {
			ep = control.DefaultEndpoint(paths)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	c, err := control.Dial(ctx, ep)
	if err != nil {
		cancel()
		return nil, nil, nil, fmt.Errorf("cannot reach relviad at %s (is it running?): %w", ep, err)
	}
	return c, ctx, cancel, nil
}

func cmdStatus(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print raw JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, ctx, cancel, err := connect(g)
	if err != nil {
		return err
	}
	defer cancel()
	defer c.Close()

	var st api.Status
	if err := c.Call(ctx, "daemon.status", nil, &st); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Version:\t%s (API %d)\n", st.Version, st.APIVersion)
	fmt.Fprintf(tw, "Host:\t%s (%s/%s)\n", st.Hostname, st.OS, st.Arch)
	fmt.Fprintf(tw, "PID:\t%d\n", st.PID)
	fmt.Fprintf(tw, "Uptime:\t%s\n", formatUptime(st.UptimeSeconds))
	fmt.Fprintf(tw, "Data dir:\t%s\n", st.DataDir)
	return tw.Flush()
}

func cmdShutdown(g globals, out io.Writer) error {
	c, ctx, cancel, err := connect(g)
	if err != nil {
		return err
	}
	defer cancel()
	defer c.Close()
	if err := c.Call(ctx, "daemon.shutdown", nil, nil); err != nil {
		return err
	}
	fmt.Fprintln(out, "relviad is shutting down")
	return nil
}

func formatUptime(secs int64) string {
	d := time.Duration(secs) * time.Second
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	var b strings.Builder
	if days > 0 {
		fmt.Fprintf(&b, "%dd ", days)
	}
	fmt.Fprintf(&b, "%s", d.Truncate(time.Second))
	return b.String()
}
