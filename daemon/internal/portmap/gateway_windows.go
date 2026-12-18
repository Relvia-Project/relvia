// SPDX-License-Identifier: GPL-3.0-or-later

package portmap

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetBestRoute = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetBestRoute")

// mibIPForwardRow is MIB_IPFORWARDROW.
type mibIPForwardRow struct {
	Dest, Mask, Policy, NextHop, IfIndex, Type, Proto, Age, NextHopAS uint32
	Metric1, Metric2, Metric3, Metric4, Metric5                       uint32
}

// defaultGateway asks Windows for the next hop towards a public address.
func defaultGateway() (netip.Addr, error) {
	// in_addr values are in network byte order in memory; on a
	// little-endian machine that's the bytes read as little-endian.
	dest := binary.LittleEndian.Uint32([]byte{8, 8, 8, 8})
	var row mibIPForwardRow
	r, _, _ := procGetBestRoute.Call(uintptr(dest), 0, uintptr(unsafe.Pointer(&row)))
	if r != 0 {
		return netip.Addr{}, windows.Errno(r)
	}
	var ip [4]byte
	binary.LittleEndian.PutUint32(ip[:], row.NextHop)
	a := netip.AddrFrom4(ip)
	if a.IsUnspecified() {
		return netip.Addr{}, errors.New("no default gateway")
	}
	return a, nil
}
