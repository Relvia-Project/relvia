// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"net"
	"net/netip"
	"slices"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// advertisedAddresses lists the addresses friends can try to reach us at:
// the manual ones first (a DDNS name or forwarded public address is a
// deliberate choice), then the listening address or, when listening on all
// interfaces, every usable interface address. Link-local addresses are
// skipped because they need a zone that can't be shared.
func advertisedAddresses(listen netip.AddrPort, manual, external []string, local []netip.Addr) []string {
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
	var v4, v6 []netip.Addr
	for _, ip := range local {
		if ip.IsLinkLocalUnicast() {
			continue
		}
		if ip.Is4() {
			v4 = append(v4, ip)
		} else if !v4only {
			v6 = append(v6, ip)
		}
	}
	// Private IPv4 first: the LAN is the most likely to work.
	slices.SortStableFunc(v4, func(a, b netip.Addr) int {
		return boolCmp(b.IsPrivate(), a.IsPrivate())
	})
	for _, ip := range append(v4, v6...) {
		add(netip.AddrPortFrom(ip, port).String())
	}
	return out
}

// interfaceAddrs lists the addresses of the interfaces that are up, other
// than loopback ones.
func interfaceAddrs() []netip.Addr {
	var out []netip.Addr
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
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
			out = append(out, ip)
		}
	}
	return out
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
