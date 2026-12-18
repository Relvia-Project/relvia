// SPDX-License-Identifier: GPL-3.0-or-later

package portmap

import (
	"bufio"
	"net/netip"
	"os"
)

// defaultGateway reads the IPv4 default route from /proc/net/route.
func defaultGateway() (netip.Addr, error) {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return netip.Addr{}, err
	}
	defer f.Close()
	return parseProcRoute(bufio.NewScanner(f))
}
