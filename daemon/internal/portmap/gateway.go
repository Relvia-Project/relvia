// SPDX-License-Identifier: GPL-3.0-or-later

package portmap

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// parseProcRoute finds the default route's gateway in /proc/net/route
// lines: "Iface Destination Gateway Flags ..." with addresses as
// little-endian hex.
func parseProcRoute(sc *bufio.Scanner) (netip.Addr, error) {
	const rtfGateway = 0x2
	best, bestMetric := netip.Addr{}, -1
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 7 || f[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil || flags&rtfGateway == 0 {
			continue
		}
		b, err := hex.DecodeString(f[2])
		if err != nil || len(b) != 4 {
			continue
		}
		metric, _ := strconv.Atoi(f[6])
		var ip [4]byte
		binary.BigEndian.PutUint32(ip[:], binary.LittleEndian.Uint32(b))
		if bestMetric < 0 || metric < bestMetric {
			best, bestMetric = netip.AddrFrom4(ip), metric
		}
	}
	if !best.IsValid() {
		return best, errors.New("no default route")
	}
	return best, nil
}
