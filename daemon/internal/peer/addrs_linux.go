// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"bufio"
	"encoding/hex"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// temporaryAddrs lists the IPv6 addresses that won't last.
func temporaryAddrs() map[netip.Addr]bool {
	f, err := os.Open("/proc/net/if_inet6")
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseIfInet6(f)
}

// parseIfInet6 finds the temporary and deprecated addresses in
// /proc/net/if_inet6, whose lines are "address index prefix scope flags
// name", all in hex but the name.
func parseIfInet6(r io.Reader) map[netip.Addr]bool {
	const temporary, deprecated = 0x01, 0x20 // IFA_F_TEMPORARY, IFA_F_DEPRECATED
	out := map[netip.Addr]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 {
			continue
		}
		b, err := hex.DecodeString(f[0])
		if err != nil {
			continue
		}
		ip, ok := netip.AddrFromSlice(b)
		flags, err := strconv.ParseUint(f[4], 16, 32)
		if ok && err == nil && flags&(temporary|deprecated) != 0 {
			out[ip] = true
		}
	}
	return out
}
