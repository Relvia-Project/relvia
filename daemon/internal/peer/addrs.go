// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// localAddr is an address of one of our interfaces.
type localAddr struct {
	ip netip.Addr
	// virtual: on an interface that only leads to containers or virtual
	// machines on this computer.
	virtual bool
	// temporary: an IPv6 privacy address, which is replaced within a day or
	// so, or one that is being phased out.
	temporary bool
}

// maxLeadingPrivate is how many private IPv4 addresses are listed before the
// others: enough for a LAN and a VPN or two, but not so many that they push
// the global IPv6 addresses out of the list.
const maxLeadingPrivate = 3

// advertisedAddresses lists the addresses friends can try to reach us at:
// the manual ones first (a DDNS name or forwarded public address is a
// deliberate choice), then the listening address or, when listening on all
// interfaces, the interface addresses that may lead to us from elsewhere.
// Link-local addresses are skipped because they need a zone that can't be
// shared, and virtual interfaces because they lead nowhere for others.
func advertisedAddresses(listen netip.AddrPort, manual, external []string, local []localAddr) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] && len(out) < identity.MaxAddresses {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, a := range append(slices.Clone(manual), external...) {
		if _, err := identity.ParseAddress(a); err == nil {
			add(a)
		}
	}
	port := listen.Port()
	ip := listen.Addr().Unmap()
	if !ip.IsUnspecified() {
		if ip.Zone() == "" {
			add(netip.AddrPortFrom(ip, port).String())
		}
		return out
	}
	v4only := ip.Is4()
	var private4, other4 []netip.Addr
	var v6 []localAddr
	for _, a := range local {
		switch {
		case a.virtual || a.ip.IsLinkLocalUnicast():
		case a.ip.Is4() && a.ip.IsPrivate():
			private4 = append(private4, a.ip)
		case a.ip.Is4():
			other4 = append(other4, a.ip)
		case !v4only:
			v6 = append(v6, a)
		}
	}
	var global6, private6 []netip.Addr
	for _, ip := range onePerPrefix(v6) {
		if ip.IsPrivate() {
			private6 = append(private6, ip)
		} else {
			global6 = append(global6, ip)
		}
	}
	// Private IPv4 first: the LAN is the most likely to work.
	lead := min(len(private4), maxLeadingPrivate)
	for _, ips := range [][]netip.Addr{private4[:lead], other4, global6, private4[lead:], private6} {
		for _, ip := range ips {
			add(netip.AddrPortFrom(ip, port).String())
		}
	}
	return out
}

// CodeReach says how far the addresses in our friend code reach.
type CodeReach string

const (
	// CodeSearching: our internet address is still being looked for, so the
	// code may be about to change.
	CodeSearching CodeReach = "searching"
	// CodeLocal: the code has only addresses on our own network. Others can
	// still use it if a friend we have in common passes their request on.
	CodeLocal CodeReach = "local"
	// CodeInternet: the code has a public address or a DNS name. Whether the
	// port is open is another matter (see Reachability).
	CodeInternet CodeReach = "internet"
)

// codeReach says how far these addresses reach, while we are or aren't still
// searching for our internet address. A public IPv6 address
// alone doesn't end the search: computers often have one from the start, but
// friends without IPv6 can't use it.
func codeReach(addrs []string, isPublic func(netip.Addr) bool, searching bool) CodeReach {
	public6 := false
	for _, a := range addrs {
		ap, err := netip.ParseAddrPort(a)
		switch {
		case err != nil: // a DNS name, which only the user can have added
			return CodeInternet
		case !isPublic(ap.Addr()):
		case isIPv4(ap.Addr()):
			return CodeInternet
		default:
			public6 = true
		}
	}
	switch {
	case searching:
		return CodeSearching
	case public6:
		return CodeInternet
	}
	return CodeLocal
}

// onePerPrefix keeps one IPv6 address of each /64 network: a lasting one if
// there is one, because friends keep our addresses for a long time.
func onePerPrefix(addrs []localAddr) []netip.Addr {
	var kept []localAddr
	at := map[netip.Prefix]int{}
	for _, a := range addrs {
		pfx := netip.PrefixFrom(a.ip, 64).Masked()
		i, ok := at[pfx]
		switch {
		case !ok:
			at[pfx] = len(kept)
			kept = append(kept, a)
		case kept[i].temporary && !a.temporary:
			kept[i] = a
		}
	}
	out := make([]netip.Addr, len(kept))
	for i, a := range kept {
		out[i] = a.ip
	}
	return out
}

// interfaceAddrs lists the addresses of the interfaces that are up, other
// than loopback ones.
func interfaceAddrs() []localAddr {
	var out []localAddr
	temporary := temporaryAddrs()
	routed := routedAddrs()
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		var ips []netip.Addr
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			pfx, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := pfx.Addr().Unmap()
			if ip.IsLoopback() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			ips = append(ips, ip)
		}
		// Whatever its name, an interface that leads to the internet is a real
		// one: with a Hyper-V external switch, "vEthernet (…)" has the
		// computer's own address.
		virtual := virtualInterface(ifc.Name) &&
			!slices.ContainsFunc(ips, func(ip netip.Addr) bool { return slices.Contains(routed, ip) })
		for _, ip := range ips {
			out = append(out, localAddr{ip: ip, virtual: virtual, temporary: temporary[ip]})
		}
	}
	return out
}

// routedAddrs are the addresses our packets to the internet leave from, one
// for each IP version that has a route there.
func routedAddrs() []netip.Addr {
	var out []netip.Addr
	// Connecting a UDP socket only looks up the route; nothing is sent.
	for _, to := range []string{"8.8.8.8:53", "[2001:4860:4860::8888]:53"} {
		c, err := net.Dial("udp", to)
		if err != nil {
			continue
		}
		out = append(out, c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap().WithZone(""))
		c.Close()
	}
	return out
}

// virtualPrefixes start the (lower-case) names of interfaces that containers
// and virtual machines are attached to.
var virtualPrefixes = []string{
	"docker", "veth", "podman", "cni", "flannel", "cali", // containers
	"virbr", "vnet", "lxcbr", "lxdbr", "incusbr", "vboxnet", "vmnet", // virtual machines
	"vethernet (", "virtualbox host-only", "vmware network adapter", // Windows
}

// dockerBridge matches the bridge of a user-defined Docker network. Others
// starting with br- are real: OpenWrt's LAN is br-lan.
var dockerBridge = regexp.MustCompile(`^br-[0-9a-f]{12}$`)

func virtualInterface(name string) bool {
	name = strings.ToLower(name)
	return dockerBridge.MatchString(name) ||
		slices.ContainsFunc(virtualPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// dialTargets orders the addresses to try for a friend: where LAN
// discovery last heard them, the last address a connection worked on, then
// the advertised ones.
func dialTargets(lan, lastAddr string, addrs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, a := range append([]string{lan, lastAddr}, addrs...) {
		if a == "" || seen[a] {
			continue
		}
		if _, err := identity.ParseAddress(a); err != nil {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out
}

// addrString formats a remote UDP address, showing IPv4 peers on a
// dual-stack socket as 192.0.2.1:47530 rather than [::ffff:192.0.2.1]:47530.
func addrString(a net.Addr) string {
	if u, ok := a.(*net.UDPAddr); ok {
		ap := u.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String()
	}
	return a.String()
}

// listenAddrPort returns the bound address of a UDP socket.
func listenAddrPort(c net.PacketConn) netip.AddrPort {
	return c.LocalAddr().(*net.UDPAddr).AddrPort()
}
