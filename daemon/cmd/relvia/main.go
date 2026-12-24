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
	"runtime"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/winsvc"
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
  id                            show your name, fingerprint and friend code
  code                          print just your friend code
  name [NAME]                   show or set the name your friends see
  identity export [--no-passphrase] FILE  back up your identity key, name,
                                friends and blocked keys (asks for a
                                passphrase, or reads $RELVIA_PASSPHRASE)
  identity import [--yes] FILE  restore a backup: this daemon becomes that
                                identity and restarts
  friends [list]                list friends and whether they're online
  friends add [--nickname N] CODE  add a friend from their friend code
  friends remove ID             remove a friend and disconnect them
  friends rename ID [NICKNAME]  set (or clear) your own name for a friend
  friends requests              list pending friend requests
  friends accept|reject ID      answer a friend request
  friends reject --all          reject every pending friend request
  friends limit ID [--up RATE] [--down RATE]  set speed limits for one friend
                                (e.g. 1M or 500K per second; 0 for none)
  friends introduce ID --to ID,...|all [--note TEXT]
                                introduce a friend to other friends of yours
  friends suggestions           list people your friends introduced you to
  friends suggestions accept [--message TEXT] ID...|all
                                add them and send them a friend request
  friends suggestions dismiss ID...|all  drop them from the list
  friends block|unblock ID      block a friend or requester / lift a block
  friends blocked               list blocked people
  friends settings [--requests on|off]  allow friend requests
  shares [list]                 list shared folders
  shares add [--name N] [--friends ID,...] [--threads N] [--watch on|off] [--rescan DUR] PATH
                                share a folder
  shares remove ID              stop sharing a folder
  shares set ID [--name N] [--all | --friends ID,...] [--threads N] [--watch on|off]
                [--rescan DUR|default]  change a share
  shares rescan [ID]            rescan one share, or all of them
  shares browse [--as FRIEND] [--only-copies] [SHARE[/PATH]]
                                list your shares or a folder in one as friends
                                get them (--as: only what that friend sees;
                                --only-copies: only files that no friend shares
                                a copy of with you)
  index [status]                show indexing progress
  index pause|resume            pause or resume hashing
  index settings [--ignore PATTERN]... [--clear-ignore] [--rescan DUR]
                                show or change the names never shared and how
                                often shares are fully rescanned
  browse [--only-copies] FRIEND [SHARE[/PATH]]
                                list a friend's shares or one of their folders
                                (--only-copies: only files that neither you nor
                                another friend shares a copy of)
  search [--kind K,...] [--friends ID,...] [--online] [--min-size S] [--max-size S]
         [--limit N] [--all] TEXT  search your friends' files and folders
  new [--kind K,...] [--friends ID,...] [--online] [--min-size S] [--max-size S]
      [--limit N]               list what your friends added lately
  get [--to DIR] FRIEND SHARE[/PATH]  download a file or folder from a friend
  downloads [list]              list downloads
  downloads pause|resume ID...  pause or resume downloads
  downloads cancel [--keep] ID...  cancel downloads (finished ones are only
                                removed from the list)
  downloads move ID... top|up|down|bottom  change the queue order
  downloads order ID... on|off  fetch in order (to preview media while it
                                downloads) or in the usual swarming order
  downloads clear               remove finished downloads from the list
  downloads show ID             show a download's sources and chunk map
  downloads settings [--dir D] [--share on|off] [--max N] [--up RATE]
                     [--down RATE] [--slots N] [--alt-up RATE] [--alt-down RATE]
                     [--schedule HH:MM-HH:MM|always|off] [--days DAYS]
                                show or change the download folder, how many
                                run at once, overall speed limits, upload slots
                                and when the alternate limits apply
  uploads                       list what friends are downloading from you
  net [status]                  show how reachable you are and why (--json)
  net check                     ask a friend to test your port again
  net set [--port N | --listen ADDR] [--upnp on|off] [--lan on|off]
          [--intros on|off] [--address HOST:PORT]... [--clear-addresses]
          [--stun on|off] [--stun-server HOST:PORT]... [--default-stun-servers]
          [--relay on|off] [--relay-limit RATE]
                                change the peer port, automatic port mapping,
                                LAN discovery, introductions, the extra
                                addresses in your friend code (e.g. a DDNS name),
                                the STUN servers asked for your address, and
                                relaying for friends who can't reach each other
  setup [--name NAME] [--download-dir DIR] [--share-downloads on|off]
        [--share DIR]... [--update-check on|off] [--yes]
                                first-run setup: name, download folder,
                                shares, update check, network check and
                                friend code (asks for anything not given,
                                unless --yes)
  update [status]               show whether a newer Relvia is available
  update check                  check now
  update on|off                 check once a day (off by default; it asks
                                relvia.drakai.xyz, which learns your IP
                                address and Relvia version, nothing else)
  log [-n N] [-f]               show the daemon's recent log lines (-f: follow)
  log level [debug|info|warn|error]
                                show or change the daemon's log level
  service [status]              show whether the Windows service is installed
                                and running (exit status 1 if it isn't
                                installed)
  service install [--user NAME | --session-user] [--daemon PATH]
                                run the relviad next to relvia as a Windows
                                service for this computer; only NAME (by
                                default, you) may control it. On an installed
                                service: update and restart it
  service uninstall             remove the service and its group (the data,
                                with the identity, stays in %ProgramData%)
  service start|stop            start the service, or stop it and wait
  service users                 list who may control the service
  service allow-user|deny-user NAME
                                let a Windows user control the service, or
                                stop them
                                (all but status and users need administrator
                                rights)
  version                       print the CLI version

IDs can be a full ID, a fingerprint (RLV-XXXX-XXXX-XXXX) or a unique prefix.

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
	case "id":
		return cmdID(g, out)
	case "code":
		return cmdCode(g, out)
	case "name":
		return cmdName(g, rest, out)
	case "identity":
		return cmdIdentity(g, rest, out)
	case "friends":
		return cmdFriends(g, rest, out)
	case "shares":
		return cmdShares(g, rest, out)
	case "index":
		return cmdIndex(g, rest, out)
	case "browse":
		return cmdBrowse(g, rest, out)
	case "search":
		return cmdSearch(g, rest, out)
	case "new":
		return cmdNew(g, rest, out)
	case "get":
		return cmdGet(g, rest, out)
	case "downloads":
		return cmdDownloads(g, rest, out)
	case "uploads":
		return cmdUploads(g, out)
	case "net":
		return cmdNet(g, rest, out)
	case "log":
		return cmdLog(g, rest, out)
	case "setup":
		return cmdSetup(g, rest, out)
	case "update":
		return cmdUpdate(g, rest, out)
	case "service":
		return cmdService(rest, out)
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

// connect dials the daemon and checks that it speaks this CLI's version of
// the control API.
func connect(g globals) (*control.Client, context.Context, context.CancelFunc, error) {
	c, ctx, cancel, _, err := connectStatus(g)
	return c, ctx, cancel, err
}

// connectStatus is connect that also returns the daemon's status.
func connectStatus(g globals) (*control.Client, context.Context, context.CancelFunc, api.Status, error) {
	var st api.Status
	c, ctx, cancel, err := connectUnchecked(g)
	if err != nil {
		return nil, nil, nil, st, err
	}
	if err := c.Call(ctx, "daemon.status", nil, &st); err != nil {
		c.Close()
		cancel()
		return nil, nil, nil, st, err
	}
	if err := checkAPI(st); err != nil {
		c.Close()
		cancel()
		return nil, nil, nil, st, err
	}
	return c, ctx, cancel, st, nil
}

// callNeeding is call for a method that needs an API feature
// (buildinfo.APIFeatures): an older daemon gets a clear error instead of
// "method not found".
func callNeeding(g globals, feature, method string, params, result any) error {
	c, ctx, cancel, st, err := connectStatus(g)
	if err != nil {
		return err
	}
	defer cancel()
	defer c.Close()
	if err := needFeature(st, feature); err != nil {
		return err
	}
	return c.Call(ctx, method, params, result)
}

// needFeature reports an error if the daemon lacks an API feature.
func needFeature(st api.Status, feature string) error {
	if slices.Contains(st.Features, feature) {
		return nil
	}
	return fmt.Errorf("relviad %s is too old for this (it lacks %q): update the daemon", st.Version, feature)
}

// checkAPI refuses a daemon with another control API version: a breaking
// change lies between them (buildinfo.APIVersion).
func checkAPI(st api.Status) error {
	if st.APIVersion == buildinfo.APIVersion {
		return nil
	}
	return fmt.Errorf("relviad %s speaks control API %d, but this relvia (%s) speaks API %d: "+
		"use the relvia that came with the daemon", st.Version, st.APIVersion, buildinfo.Version,
		buildinfo.APIVersion)
}

// connectUnchecked dials the daemon without checking its API version (for
// daemon.status, which every version answers).
func connectUnchecked(g globals) (*control.Client, context.Context, context.CancelFunc, error) {
	ep := g.endpoint
	// With nothing chosen, a Windows service stands in for a daemon of
	// our own.
	fallback := false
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
			fallback = runtime.GOOS == "windows" && !paths.Overridden
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	c, used, err := dialFallback(ctx, ep, fallback)
	if err != nil {
		cancel()
		var denied *serviceDeniedError
		if errors.As(err, &denied) {
			return nil, nil, nil, err
		}
		return nil, nil, nil, fmt.Errorf("cannot reach relviad at %s (is it running?): %w", used, err)
	}
	return c, ctx, cancel, nil
}

func cmdStatus(g globals, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print raw JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, ctx, cancel, err := connectUnchecked(g) // shows any version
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
	if err := checkAPI(st); err != nil {
		fmt.Fprintf(tw, "Warning:\t%v\n", err)
	}
	fmt.Fprintf(tw, "Host:\t%s (%s/%s)\n", st.Hostname, st.OS, st.Arch)
	fmt.Fprintf(tw, "PID:\t%d\n", st.PID)
	fmt.Fprintf(tw, "Uptime:\t%s\n", formatUptime(st.UptimeSeconds))
	fmt.Fprintf(tw, "Data dir:\t%s\n", st.DataDir)
	if st.Service {
		fmt.Fprintf(tw, "Service:\tyes (shared by the members of %q)\n", winsvc.Group)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if checkAPI(st) == nil && needFeature(st, "update") == nil {
		var us api.UpdateStatus
		if err := c.Call(ctx, "update.status", nil, &us); err == nil && us.Available {
			fmt.Fprintln(out)
			fmt.Fprintln(out, updateAdvice(us))
		}
	}
	return nil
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
