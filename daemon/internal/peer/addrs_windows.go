// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"errors"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// temporaryAddrs lists the IPv6 addresses that won't last.
func temporaryAddrs() map[netip.Addr]bool {
	size := uint32(16 << 10)
	for range 3 {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET6, windows.GAA_FLAG_SKIP_ANYCAST|
			windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			continue // size is now what it takes
		}
		if err != nil {
			return nil
		}
		out := map[netip.Addr]bool{}
		for a := first; a != nil; a = a.Next {
			for u := a.FirstUnicastAddress; u != nil; u = u.Next {
				// A privacy address, or one that is being phased out.
				if u.SuffixOrigin != windows.IpSuffixOriginRandom && u.DadState != windows.IpDadStateDeprecated {
					continue
				}
				if ip, ok := netip.AddrFromSlice(u.Address.IP()); ok {
					out[ip.Unmap()] = true
				}
			}
		}
		return out
	}
	return nil
}
