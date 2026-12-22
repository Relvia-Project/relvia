// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"fmt"
	"net/netip"
	"slices"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/portmap"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Class is how reachable a node is from the internet.
type Class string

const (
	ClassUnknown   Class = "unknown"
	ClassPublic    Class = "public"    // not behind NAT (or the port is forwarded)
	ClassMapped    Class = "mapped"    // the router forwards the port (UPnP, PCP, NAT-PMP)
	ClassNAT       Class = "nat"       // behind NAT; hole punching should work
	ClassSymmetric Class = "symmetric" // a new external port per destination
	ClassCGNAT     Class = "cgnat"     // the router itself is behind another NAT
)

// PortState says whether friends' fresh connections reach us.
type PortState string

const (
	PortUnknown PortState = "unknown"
	PortOpen    PortState = "open"
	PortMapped  PortState = "mapped"
	PortClosed  PortState = "closed"
)

var classProto = map[Class]pb.ReachClass{
	ClassUnknown: pb.ReachClass_REACH_UNKNOWN, ClassPublic: pb.ReachClass_REACH_PUBLIC,
	ClassMapped: pb.ReachClass_REACH_MAPPED, ClassNAT: pb.ReachClass_REACH_NAT,
	ClassSymmetric: pb.ReachClass_REACH_SYMMETRIC, ClassCGNAT: pb.ReachClass_REACH_CGNAT,
}

var portProto = map[PortState]pb.PortStatus{
	PortUnknown: pb.PortStatus_PORT_UNKNOWN, PortOpen: pb.PortStatus_PORT_OPEN,
	PortMapped: pb.PortStatus_PORT_MAPPED, PortClosed: pb.PortStatus_PORT_CLOSED,
}

func classFromProto(c pb.ReachClass) Class {
	for k, v := range classProto {
		if v == c {
			return k
		}
	}
	return ClassUnknown
}

func portFromProto(p pb.PortStatus) PortState {
	for k, v := range portProto {
		if v == p {
			return k
		}
	}
	return PortUnknown
}

// Observation is where a connected friend, or a STUN server, sees our
// socket.
type Observation struct {
	Friend identity.PeerID
	// Server is the STUN server that saw us (Friend is then zero).
	Server string
	// Name is who saw us, for explanations: the friend's name or the
	// server.
	Name string
	Addr netip.AddrPort
	// Outside means the friend reached us over the internet (the address
	// is public), not from our own network.
	Outside bool
}

// DialBack is the latest test of whether a fresh connection reaches us.
type DialBack struct {
	State   PortState // open, mapped (the mapped port worked), closed or unknown
	Address string    // the address tested
	Friend  identity.PeerID
	At      time.Time
	Error   string
	Running bool
}

// Reachability is our diagnosis. Class and Port are about IPv4, unless IPv6
// is set.
type Reachability struct {
	Class Class
	Port  PortState
	// IPv6: only IPv6 is known to let friends in, so Class (public) and Port
	// (open) are about that.
	IPv6 bool
	// IPv6Port is what the port test over IPv6 found.
	IPv6Port PortState
	// Symmetric: friends outside saw different external ports for our one
	// socket. CGNAT: the router's external address isn't public, or isn't
	// the one friends see.
	Symmetric bool
	CGNAT     bool
	DoubleNAT bool // the router's external address is a private one
	// External lists the public addresses friends can reach us at, best
	// first (the mapped one, then the one friends see).
	External     []string
	Observations []Observation
	Mapping      portmap.Status
	DialBack     DialBack
	STUN         STUNStatus
	ListenPort   uint16
	// Settings.
	PortMapping   bool
	LANDiscovery  bool
	Introductions bool
	// Relay is whether we relay for friends, and what we carry now.
	Relay RelayStatus

	Summary     string
	Explanation string
	Suggestions []string
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// isPublicAddr says whether an address is reachable on the internet:
// global unicast and not private, CGNAT, or documentation space.
func isPublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || cgnatPrefix.Contains(a) {
		return false
	}
	for _, p := range reservedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var reservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// classInput is what classification looks at.
type classInput struct {
	local      map[netip.Addr]bool // our interface addresses
	obs        []Observation       // from current sessions
	mapping    portmap.Status
	dialBack   DialBack // the test over IPv4
	dialBack6  DialBack // the test over IPv6
	listenPort uint16
}

// classify diagnoses reachability from what friends and the router told us.
//
// IPv4 and IPv6 are looked at separately. Nearly every IPv6 address is a
// public one, seen from outside just as it is here, but most home routers
// still block incoming connections to it. Being seen at our own IPv6 address
// therefore says nothing about being reachable: only a port test does.
func classify(in classInput) Reachability {
	r := Reachability{Class: ClassUnknown, Port: PortUnknown, Mapping: in.mapping,
		DialBack: in.dialBack, IPv6Port: PortUnknown, Observations: in.obs, ListenPort: in.listenPort}

	// Public observations: what friends outside see.
	var outside, outside4 []netip.AddrPort
	direct := false // over IPv4
	for _, o := range in.obs {
		if !o.Outside {
			continue
		}
		outside = append(outside, o.Addr)
		if isIPv4(o.Addr.Addr()) {
			outside4 = append(outside4, o.Addr)
			direct = direct || in.local[o.Addr.Addr()]
		}
	}
	// Different ports for one IP mean a new mapping per destination. Only
	// observations made together are compared: one round of STUN answers
	// with each other, live friends with each other. A STUN answer from
	// minutes ago may describe a mapping the NAT has since replaced (it
	// expired, or Linux moved it to dodge a clash with a punch attempt).
	type key struct {
		stun bool
		ip   netip.Addr
	}
	ports := map[key]map[uint16]bool{}
	for _, o := range in.obs {
		if !o.Outside || !isIPv4(o.Addr.Addr()) {
			continue
		}
		k := key{o.Server != "", o.Addr.Addr()}
		if ports[k] == nil {
			ports[k] = map[uint16]bool{}
		}
		ports[k][o.Addr.Port()] = true
	}
	for _, ps := range ports {
		if len(ps) > 1 {
			r.Symmetric = true
		}
	}

	// The router's own external address says whether there's another NAT
	// above it.
	routerIP := in.mapping.RouterExternalIP
	if routerIP.IsValid() && !direct {
		switch {
		case cgnatPrefix.Contains(routerIP):
			r.CGNAT = true
		case !isPublicAddr(routerIP):
			r.CGNAT, r.DoubleNAT = true, true
		case isIPv4(routerIP) && len(outside4) > 0 && !slices.ContainsFunc(outside4, func(a netip.AddrPort) bool { return a.Addr() == routerIP }):
			r.CGNAT = true
		}
	}
	mapped := in.mapping.State == portmap.StateMapped && !r.CGNAT

	// External addresses worth advertising.
	if mapped && isPublicAddr(in.mapping.External.Addr()) {
		r.External = append(r.External, in.mapping.External.String())
	}
	for _, a := range outside {
		if r.Symmetric && isIPv4(a.Addr()) {
			continue
		}
		if s := a.String(); !slices.Contains(r.External, s) {
			r.External = append(r.External, s)
		}
	}

	switch in.dialBack.State {
	case PortOpen, PortMapped:
		r.Port = in.dialBack.State
	case PortClosed:
		r.Port = PortClosed
	default:
		if mapped {
			r.Port = PortMapped
		}
	}

	switch {
	case direct:
		r.Class = ClassPublic
	case r.CGNAT:
		r.Class = ClassCGNAT
	case mapped:
		r.Class = ClassMapped
	case r.Port == PortOpen:
		// Behind NAT, but fresh connections get through: the port is
		// forwarded by hand (or the NAT lets everything in).
		r.Class = ClassPublic
	case r.Symmetric:
		r.Class = ClassSymmetric
	case len(outside4) > 0:
		r.Class = ClassNAT
	}

	// A test of an IPv6 address we no longer have says nothing.
	if a, err := netip.ParseAddrPort(in.dialBack6.Address); err == nil && (in.local[a.Addr()] ||
		slices.ContainsFunc(outside, func(o netip.AddrPort) bool { return o.Addr() == a.Addr() })) {
		r.IPv6Port = in.dialBack6.State
	}
	if r.IPv6Port == PortOpen && r.Port != PortOpen && r.Port != PortMapped {
		r.IPv6, r.Class, r.Port, r.DialBack = true, ClassPublic, PortOpen, in.dialBack6
	}
	return r
}

func isIPv4(a netip.Addr) bool { return a.Unmap().Is4() }

func mappingName(p portmap.Protocol) string {
	switch p {
	case portmap.UPnP:
		return "UPnP"
	case portmap.PCP:
		return "PCP"
	case portmap.NATPMP:
		return "NAT-PMP"
	}
	return string(p)
}

// explain fills in the plain-language diagnosis.
func (r *Reachability) explain(lanAddr string) {
	port := r.ListenPort
	forward := fmt.Sprintf("forward UDP port %d on your router to this computer", port)
	if lanAddr != "" {
		forward = fmt.Sprintf("forward UDP port %d on your router to this computer (%s)", port, lanAddr)
	}
	enableMapping := "turn on UPnP or NAT-PMP in your router's settings"
	if !r.PortMapping {
		enableMapping = "turn on automatic port mapping (UPnP / NAT-PMP) in Relvia and on your router"
	}
	outsideCount, seen6 := 0, false // over IPv4; at all over IPv6
	for _, o := range r.Observations {
		if o.Outside && isIPv4(o.Addr.Addr()) {
			outsideCount++
		} else if o.Outside {
			seen6 = true
		}
	}
	r.Suggestions = nil
	seen := r.seenBy()
	switch r.Class {
	case ClassPublic:
		switch {
		case r.IPv6:
			r.Summary = "Reachable over IPv6: friends who have it can connect to you directly."
			r.Explanation = "A friend's test connection over IPv6 got through. Friends without IPv6 " +
				"can't use that, and your port isn't known to be open over IPv4."
			if !r.CGNAT {
				r.Suggestions = append(r.Suggestions,
					"To be reachable by friends without IPv6 too, "+enableMapping+", or "+forward+".")
			}
		case r.Port == PortClosed:
			r.Summary = "Your address is public, but incoming connections are blocked."
			r.Explanation = "Friends see you at your own address, so there's no router in the way, but a " +
				"friend's test connection didn't get through. A firewall is probably dropping it."
			r.Suggestions = append(r.Suggestions,
				fmt.Sprintf("Allow incoming UDP port %d in your firewall (Windows Defender Firewall, ufw, firewalld, …).", port))
		case r.Port == PortOpen:
			r.Summary = "Reachable: friends can connect to you directly."
			r.Explanation = "A friend's test connection got through, so your port is open (forwarded on " +
				"your router, or there's no router in the way)."
		default:
			r.Summary = "You have a public address."
			r.Explanation = "You're seen at your own address, so there's no router in the way. Whether " +
				"friends' connections get through a firewall hasn't been tested yet; it will be once a " +
				"friend outside your network is online."
		}
		r.Explanation += seen
	case ClassMapped:
		via := mappingName(r.Mapping.Protocol)
		if r.Port == PortClosed {
			r.Summary = "Your router says the port is open, but connections don't get through."
			r.Explanation = fmt.Sprintf("Your router forwarded UDP port %d by %s, but a friend's test connection "+
				"didn't arrive. Another firewall, or a second router in front of yours, may be blocking it.", r.Mapping.External.Port(), via)
			r.Suggestions = append(r.Suggestions,
				"Check for a second router (for example your provider's modem) and put it in bridge mode, or forward the port there too.",
				fmt.Sprintf("Allow incoming UDP port %d in this computer's firewall.", port))
		} else {
			r.Summary = "Reachable: your router forwards the port automatically."
			r.Explanation = fmt.Sprintf("Your router opened UDP port %d for Relvia (%s), so friends can connect to you directly.",
				r.Mapping.External.Port(), via)
		}
	case ClassNAT:
		r.Summary = "Behind a router (NAT) without an open port."
		r.Explanation = "Friends whose port is open can connect to you, and you to them. Friends who are " +
			"behind NAT too can still connect when a friend you both have is online to introduce you." + seen
		if outsideCount == 1 {
			r.Explanation += " Only one has seen you from outside your network so far, so the type of NAT isn't certain yet."
		}
		r.Suggestions = append(r.Suggestions,
			"To be reachable by everyone, "+enableMapping+", or "+forward+".")
	case ClassSymmetric:
		r.Summary = "Behind a symmetric NAT: hole punching rarely works."
		r.Explanation = "Your router uses a different external port for every address you connect to, so " +
			"introductions through a mutual friend usually fail. Friends whose port is open can still " +
			"connect to you, and you to them." + seen
		r.Suggestions = append(r.Suggestions,
			"Make your port reachable: "+enableMapping+", or "+forward+".",
			"Some routers have a setting for \"endpoint-independent\" or \"full cone\" NAT, which fixes this.")
	case ClassCGNAT:
		if r.DoubleNAT {
			r.Summary = "Behind two routers (double NAT)."
			r.Explanation = fmt.Sprintf("Your router's own internet address (%s) is a private one, so another "+
				"router sits in front of it. Opening a port on your router alone doesn't help.", r.Mapping.RouterExternalIP)
			r.Suggestions = append(r.Suggestions,
				"Put the outer router (often your provider's modem) in bridge mode, or forward the port on both routers.")
		} else {
			r.Summary = "Behind carrier-grade NAT (CGNAT)."
			r.Explanation = "Your internet provider shares one public address among many customers, so " +
				"your router can't open ports and friends can't connect to you. You can still connect " +
				"to friends whose port is open."
			if r.Mapping.RouterExternalIP.IsValid() {
				r.Explanation += fmt.Sprintf(" Your router's internet address is %s, not the one you're seen at from outside.", r.Mapping.RouterExternalIP)
			}
			r.Explanation += seen
			r.Suggestions = append(r.Suggestions,
				"Ask your provider for a public IPv4 address; some offer it free on request.")
			switch {
			case !seen6:
				r.Suggestions = append(r.Suggestions,
					"If your provider offers IPv6, turn it on: IPv6 addresses aren't shared.")
			case r.IPv6Port == PortClosed:
				r.Suggestions = append(r.Suggestions,
					fmt.Sprintf("You have IPv6, but a friend's test connection over it was blocked. Allow incoming "+
						"UDP port %d for this computer in your router's IPv6 firewall, and in this computer's own.", port))
			}
		}
	default:
		r.Summary = "Not known yet."
		r.Explanation = "Reachability is worked out with the help of friends outside your network. " +
			"None is connected yet."
		switch {
		case seen6:
			r.Summary = "Not known yet: you've only been seen over IPv6."
			r.Explanation = "Whether friends can reach you over IPv4 isn't known yet. You have a public IPv6 " +
				"address, but most routers block incoming connections to those. "
			if r.IPv6Port == PortClosed {
				r.Explanation += "A friend's test connection over IPv6 didn't get through."
				r.Suggestions = append(r.Suggestions,
					fmt.Sprintf("Allow incoming UDP port %d for this computer in your router's IPv6 firewall, "+
						"and in this computer's own.", port))
			} else {
				r.Explanation += "It will be tested once a friend who has IPv6 is online."
			}
			r.Explanation += seen
		case r.STUN.Running && len(r.STUN.Results) == 0:
			r.Explanation = "Asking public STUN servers for your internet address…"
		case r.STUN.State == STUNOK || r.STUN.State == STUNFailed || r.STUN.State == STUNUnavailable:
			r.Explanation = "Reachability is worked out with the help of friends outside your network and " +
				"public STUN servers. No friend outside your network is connected, and no STUN server answered."
		}
		if r.Mapping.State == portmap.StateMapped {
			r.Summary = "Your router forwards the port automatically."
			r.Explanation = fmt.Sprintf("Your router opened UDP port %d for Relvia (%s). A friend outside "+
				"your network will confirm it works once one is online.", r.Mapping.External.Port(), mappingName(r.Mapping.Protocol))
		}
	}
}

// seenBy says where we were seen from and by whom, grouped by address:
// " Seen at 203.0.113.5:47530 by Alice and STUN (stun.example.com)."
func (r *Reachability) seenBy() string {
	type group struct {
		addr  netip.AddrPort
		names []string
	}
	var groups []group
	for _, o := range r.Observations {
		if !o.Outside {
			continue
		}
		name := o.Name
		if o.Server != "" {
			name = "STUN (" + o.Server + ")"
		} else if name == "" {
			name = o.Friend.Fingerprint()
		}
		i := slices.IndexFunc(groups, func(g group) bool { return g.addr == o.Addr })
		if i < 0 {
			groups = append(groups, group{addr: o.Addr})
			i = len(groups) - 1
		}
		groups[i].names = append(groups[i].names, name)
	}
	if len(groups) == 0 {
		return ""
	}
	out := " Seen"
	for i, g := range groups {
		if i > 0 {
			out += ";"
		}
		out += " at " + g.addr.String() + " by " + andList(g.names)
	}
	return out + "."
}

func andList(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	out := ""
	for i, v := range s[:len(s)-1] {
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out + " and " + s[len(s)-1]
}

// unreachableReason explains why an offline friend can't be reached, from
// both sides' reachability. It returns "" when there's nothing specific to
// say (they may simply be offline).
func unreachableReason(ours Reachability, theirClass Class, theirPort PortState, noAddresses bool, introTried, introFound bool) string {
	ourOpen := ours.Port == PortOpen || ours.Port == PortMapped || ours.Class == ClassMapped
	theirOpen := theirPort == PortOpen || theirPort == PortMapped || theirClass == ClassMapped
	hard := func(c Class) bool { return c == ClassCGNAT || c == ClassSymmetric }
	label := func(c Class) string {
		if c == ClassCGNAT {
			return "carrier-grade NAT"
		}
		return "a symmetric NAT"
	}
	switch {
	case hard(ours.Class) && hard(theirClass) && !ourOpen && !theirOpen:
		if ours.Class == theirClass {
			return "Both of you are behind " + label(ours.Class) + ", so a direct connection isn't possible."
		}
		return "You are behind " + label(ours.Class) + " and they are behind " + label(theirClass) +
			", so a direct connection isn't possible."
	case hard(theirClass) && !ourOpen && !theirOpen:
		return fmt.Sprintf("They are behind %s, so they can only connect out, and your port isn't open. "+
			"Opening UDP port %d on your router (UPnP or port forwarding) would let them connect to you.", label(theirClass), ours.ListenPort)
	case hard(ours.Class) && !theirOpen && theirClass != ClassUnknown:
		return "You are behind " + label(ours.Class) + ", so you can only connect out, and their port isn't open. " +
			"They could open their port (UPnP or port forwarding) so you can connect to them."
	case noAddresses && !introFound:
		return "No address is known for them, and no friend you both have could introduce you. " +
			"Ask them for a new friend code."
	case !ourOpen && !theirOpen && theirClass == ClassNAT && (ours.Class == ClassNAT || ours.Class == ClassUnknown):
		if introTried && !introFound {
			return "Both of you are behind NAT without an open port. A friend you both have can introduce " +
				"you, but none who is online could."
		}
		return "Both of you are behind NAT without an open port; a friend you both have must be online to introduce you."
	}
	return ""
}
