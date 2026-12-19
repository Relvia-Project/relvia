// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// call connects, makes one call and closes.
func call(g globals, method string, params, result any) error {
	c, ctx, cancel, err := connect(g)
	if err != nil {
		return err
	}
	defer cancel()
	defer c.Close()
	return c.Call(ctx, method, params, result)
}

func cmdPair(g globals, out io.Writer) error {
	var st api.RemoteStatus
	if err := call(g, "remote.status", nil, &st); err != nil {
		return err
	}
	var pc api.PairingCode
	if err := call(g, "remote.createPairingCode", nil, &pc); err != nil {
		return err
	}
	fmt.Fprintf(out, "Pairing code: %s\n", pc.Code)
	fmt.Fprintf(out, "Valid until:  %s (single use)\n\n", pc.ExpiresAt.Local().Format(time.Kitchen))
	fmt.Fprintln(out, "In the Relvia GUI, choose File > Connect To > Add Remote Daemon, and enter")
	fmt.Fprintf(out, "this machine's address, port %s and the code above.\n", portOf(st))
	fmt.Fprintf(out, "Certificate fingerprint (the GUI shows it in Settings > Remote Control):\n  %s\n", st.Fingerprint)
	if !pc.Listening {
		fmt.Fprintln(out, "\nNote: remote control is currently OFF, so the code can't be used yet.")
		fmt.Fprintln(out, "Turn it on with: relvia remote enable")
	}
	return nil
}

func portOf(st api.RemoteStatus) string {
	addr := st.Address
	if addr == "" {
		addr = st.Listen
	}
	if _, port, err := net.SplitHostPort(addr); err == nil {
		return port
	}
	return "47531"
}

func cmdRemote(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	var st api.RemoteStatus
	switch args[0] {
	case "status":
		if err := call(g, "remote.status", nil, &st); err != nil {
			return err
		}
	case "enable":
		fs := flag.NewFlagSet("remote enable", flag.ContinueOnError)
		listen := fs.String("listen", "", "address to listen on (default :47531)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *listen == "" {
			// Keep the configured address.
			if err := call(g, "remote.status", nil, &st); err != nil {
				return err
			}
			*listen = st.Listen
		}
		if err := call(g, "remote.configure", api.RemoteConfigureParams{Enabled: true, Listen: *listen}, &st); err != nil {
			return err
		}
	case "disable":
		if err := call(g, "remote.status", nil, &st); err != nil {
			return err
		}
		if err := call(g, "remote.configure", api.RemoteConfigureParams{Enabled: false, Listen: st.Listen}, &st); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown remote command %q (status, enable, disable)", args[0])
	}

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	state := "disabled"
	switch {
	case st.Listening:
		state = "listening on " + st.Address
	case st.Enabled:
		state = "enabled but not listening"
		if st.Error != "" {
			state += ": " + st.Error
		}
	}
	fmt.Fprintf(tw, "Remote control:\t%s\n", state)
	fmt.Fprintf(tw, "Configured address:\t%s\n", st.Listen)
	if st.ManagedByCommandLine {
		fmt.Fprintf(tw, "\t(set by relviad --remote-listen / RELVIA_REMOTE_LISTEN)\n")
	}
	fmt.Fprintf(tw, "Fingerprint:\t%s\n", st.Fingerprint)
	fmt.Fprintf(tw, "Active pairing codes:\t%d\n", st.ActivePairingCodes)
	return tw.Flush()
}

func cmdControllers(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		var list []api.Controller
		if err := call(g, "controllers.list", nil, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "No paired GUIs. Pair one with: relvia pair")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tPAIRED\tLAST SEEN\tFROM")
		for _, c := range list {
			seen := "never"
			if c.Connected {
				seen = "connected now"
			} else if c.LastSeenAt != nil {
				seen = c.LastSeenAt.Local().Format("2006-01-02 15:04")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.ID, c.Name,
				c.CreatedAt.Local().Format("2006-01-02"), seen, c.LastAddr)
		}
		return tw.Flush()
	case "revoke":
		if len(args) != 2 {
			return errors.New("usage: relvia controllers revoke ID")
		}
		if err := call(g, "controllers.revoke", api.ControllerIDParams{ID: args[1]}, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Revoked; that GUI has been disconnected and must pair again.")
		return nil
	case "rename":
		if len(args) != 3 {
			return errors.New("usage: relvia controllers rename ID NAME")
		}
		return call(g, "controllers.rename", api.ControllerRenameParams{ID: args[1], Name: args[2]}, nil)
	}
	return fmt.Errorf("unknown controllers command %q (list, revoke, rename)", args[0])
}
