// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// classNames are the reachability classes as shown to people.
var classNames = map[string]string{
	"unknown":   "unknown",
	"public":    "public (reachable)",
	"mapped":    "port mapped by the router",
	"nat":       "behind NAT",
	"symmetric": "behind a symmetric NAT",
	"cgnat":     "behind carrier-grade NAT",
}

var portNames = map[string]string{
	"unknown": "not tested",
	"open":    "open",
	"mapped":  "open, mapped by the router",
	"closed":  "closed",
}

var mappingNames = map[string]string{"upnp": "UPnP", "pcp": "PCP", "natpmp": "NAT-PMP"}

func onOffText(b *bool) string {
	if b != nil && *b {
		return "on"
	}
	return "off"
}

func mappingText(pm api.PortMapping) string {
	switch pm.State {
	case "mapped":
		s := fmt.Sprintf("mapped by %s", mappingNames[pm.Protocol])
		if pm.External != "" {
			s += " to " + pm.External
		}
		if pm.Expires != nil {
			s += fmt.Sprintf(" (renewed before %s)", pm.Expires.Local().Format(time.Kitchen))
		}
		return s
	case "probing":
		return "looking for the router…"
	case "unavailable", "failed":
		return pm.State + ": " + pm.Error
	}
	return pm.State
}

func stunText(s api.STUNStatus) string {
	switch s.State {
	case "off":
		return "off"
	case "pending":
		return "asking…"
	case "unavailable":
		return "not asked: " + s.Error
	}
	var seen []string
	for _, a := range s.Answers {
		if a.Mapped != "" {
			seen = append(seen, a.Mapped+" by "+a.Server)
		} else {
			seen = append(seen, a.Server+": "+a.Error)
		}
	}
	text := strings.Join(seen, "; ")
	if s.State == "failed" {
		text = "no answer (" + text + ")"
	}
	if s.Running {
		text += " (asking again…)"
	} else if s.At != nil {
		text += " at " + s.At.Local().Format(time.Kitchen)
	}
	return text
}

func printNetStatus(out io.Writer, st api.NetStatus) error {
	fmt.Fprintf(out, "%s\n%s\n", st.Summary, wrap(st.Explanation, 78))
	for _, s := range st.Suggestions {
		fmt.Fprintf(out, "\n  • %s", wrap(s, 74))
	}
	if len(st.Suggestions) > 0 {
		fmt.Fprintln(out)
	}
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	listen := st.ListenAddress
	if st.ListenError != "" {
		listen = "NOT LISTENING: " + st.ListenError
	}
	fmt.Fprintf(tw, "Peer port:\tUDP %s\n", listen)
	fmt.Fprintf(tw, "Reachability:\t%s\n", classNames[st.Class])
	pt := portNames[st.Port]
	if t := st.PortTest; t.Running {
		pt += " (testing now…)"
	} else if t.At != nil {
		pt += fmt.Sprintf(" (tested by %s at %s, %s)", t.FriendName, t.At.Local().Format(time.Kitchen), t.Address)
	}
	fmt.Fprintf(tw, "Port:\t%s\n", pt)
	if st.PortTest.Error != "" && !st.PortTest.Running {
		fmt.Fprintf(tw, "\t%s\n", st.PortTest.Error)
	}
	fmt.Fprintf(tw, "Port mapping:\t%s\n", mappingText(st.PortMapping))
	if ip := st.PortMapping.RouterExternalIP; ip != "" {
		fmt.Fprintf(tw, "Router's address:\t%s\n", ip)
	}
	if len(st.External) > 0 {
		fmt.Fprintf(tw, "Public address:\t%s\n", strings.Join(st.External, ", "))
	}
	for i, o := range st.Observations {
		label := ""
		if i == 0 {
			label = "Seen at:"
		}
		by := o.Name
		if o.Source == "stun" {
			by = "STUN server " + o.Server
		}
		where := "over the internet"
		if !o.Outside {
			where = "on your network"
		}
		fmt.Fprintf(tw, "%s\t%s by %s (%s)\n", label, o.Address, by, where)
	}
	fmt.Fprintf(tw, "STUN:\t%s\n", stunText(st.STUN))
	fmt.Fprintf(tw, "Friend code addresses:\t%s\n", strings.Join(st.Addresses, ", "))
	s := st.Settings
	fmt.Fprintf(tw, "LAN discovery:\t%s\n", onOffText(s.LANDiscovery))
	fmt.Fprintf(tw, "Introductions:\t%s\n", onOffText(s.Introductions))
	fmt.Fprintf(tw, "Relay for friends:\t%s\n", relayText(st.Relay))
	for _, c := range st.Relay.Circuits {
		fmt.Fprintf(tw, "\t%s <-> %s, %s since %s\n", c.FromName, c.ToName, formatBytes(c.Bytes),
			c.Since.Local().Format(time.Kitchen))
	}
	if st.UnreachableFriends > 0 {
		fmt.Fprintf(tw, "Unreachable friends:\t%d (no method worked in their last attempts; see relvia friends)\n", st.UnreachableFriends)
	}
	return tw.Flush()
}

// wrap breaks text into lines of at most width characters.
func wrap(s string, width int) string {
	var b strings.Builder
	line := 0
	for i, w := range strings.Fields(s) {
		if i > 0 {
			if line+1+len(w) > width {
				b.WriteString("\n")
				line = 0
			} else {
				b.WriteString(" ")
				line++
			}
		}
		b.WriteString(w)
		line += len(w)
	}
	return b.String()
}

func cmdNet(g globals, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "status", "check":
		fs := flag.NewFlagSet("net "+args[0], flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print raw JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		method := "net.status"
		if args[0] == "check" {
			method = "net.check"
		}
		var st api.NetStatus
		if err := call(g, method, nil, &st); err != nil {
			return err
		}
		if *asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		if args[0] == "check" && st.PortTest.Running {
			fmt.Fprintln(out, "A friend is testing your port; run \"relvia net\" in a few seconds for the result.")
			fmt.Fprintln(out)
		} else if args[0] == "check" {
			fmt.Fprintln(out, "No friend outside your network is online to test your port right now.")
			fmt.Fprintln(out)
		}
		return printNetStatus(out, st)

	case "set":
		fs := flag.NewFlagSet("net set", flag.ContinueOnError)
		port := fs.Int("port", 0, "UDP port friends connect to")
		listen := fs.String("listen", "", "full listen address, e.g. :47530 or 192.168.1.5:47530")
		mapping := fs.String("upnp", "", "automatic port mapping (UPnP, PCP, NAT-PMP): on or off")
		lan := fs.String("lan", "", "LAN discovery: on or off")
		intros := fs.String("intros", "", "introductions through mutual friends: on or off")
		var addrs multiFlag
		fs.Var(&addrs, "address", "extra address for your friend code, host:port (repeatable)")
		clear := fs.Bool("clear-addresses", false, "remove the extra addresses")
		stunFlag := fs.String("stun", "", "ask public STUN servers for your internet address: on or off")
		var stunServers multiFlag
		fs.Var(&stunServers, "stun-server", "STUN server to ask, host:port (repeatable; replaces the list)")
		stunDefaults := fs.Bool("default-stun-servers", false, "go back to the default STUN servers")
		relay := fs.String("relay", "", "relay connections between friends who can't reach each other: on or off")
		relayLimit := fs.String("relay-limit", "", "speed cap over everything relayed, e.g. 1MiB/s, 500KB/s or none")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("usage: relvia net set [--port N | --listen ADDR] [--upnp on|off] [--lan on|off] [--intros on|off] " +
				"[--address HOST:PORT]... [--clear-addresses] [--stun on|off] [--stun-server HOST:PORT]... [--default-stun-servers] " +
				"[--relay on|off] [--relay-limit RATE]")
		}
		var p api.NetSettings
		var err error
		if *port != 0 {
			p.ListenPort = port
		}
		if *listen != "" {
			p.ListenAddress = listen
		}
		if p.PortMapping, err = parseOnOff("upnp", *mapping); err != nil {
			return err
		}
		if p.LANDiscovery, err = parseOnOff("lan", *lan); err != nil {
			return err
		}
		if p.Introductions, err = parseOnOff("intros", *intros); err != nil {
			return err
		}
		if p.STUN, err = parseOnOff("stun", *stunFlag); err != nil {
			return err
		}
		if p.Relay, err = parseOnOff("relay", *relay); err != nil {
			return err
		}
		if *relayLimit != "" {
			n, err := parseRate(*relayLimit)
			if err != nil {
				return fmt.Errorf("--relay-limit: %w", err)
			}
			p.RelayLimit = &n
		}
		if *stunDefaults || len(stunServers) > 0 {
			list := []string(stunServers)
			if list == nil {
				list = []string{}
			}
			p.STUNServers = &list
		}
		if *clear || len(addrs) > 0 {
			list := []string(addrs)
			if list == nil {
				list = []string{}
			}
			p.Addresses = &list
		}
		var out2 api.NetSettings
		if err := call(g, "net.setSettings", p, &out2); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		managed := ""
		if out2.ListenManaged {
			managed = " (set on the daemon's command line)"
		}
		fmt.Fprintf(tw, "Listen address:\t%s%s\n", *out2.ListenAddress, managed)
		fmt.Fprintf(tw, "Port mapping:\t%s\n", onOffText(out2.PortMapping))
		fmt.Fprintf(tw, "LAN discovery:\t%s\n", onOffText(out2.LANDiscovery))
		fmt.Fprintf(tw, "Introductions:\t%s\n", onOffText(out2.Introductions))
		extra := "none"
		if out2.Addresses != nil && len(*out2.Addresses) > 0 {
			extra = strings.Join(*out2.Addresses, ", ")
		}
		fmt.Fprintf(tw, "Extra addresses:\t%s\n", extra)
		servers := ""
		if out2.STUNServers != nil {
			servers = " (" + strings.Join(*out2.STUNServers, ", ") + ")"
		}
		fmt.Fprintf(tw, "STUN:\t%s%s\n", onOffText(out2.STUN), servers)
		var limit int64
		if out2.RelayLimit != nil {
			limit = *out2.RelayLimit
		}
		fmt.Fprintf(tw, "Relay for friends:\t%s (limit %s)\n", onOffText(out2.Relay), limitText(limit))
		return tw.Flush()
	}
	return fmt.Errorf("unknown net command %q (want status, check or set)", args[0])
}

// relayText describes whether we relay, with the cap and what we carry.
func relayText(r api.RelayStatus) string {
	if !r.Enabled {
		return "off"
	}
	s := "on, limit " + limitText(r.Limit)
	switch n := len(r.Circuits); n {
	case 0:
	case 1:
		s += ", relaying 1 connection now:"
	default:
		s += fmt.Sprintf(", relaying %d connections now:", n)
	}
	return s
}

// multiFlag collects a repeated flag.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
