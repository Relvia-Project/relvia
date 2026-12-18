// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !linux && !windows

package portmap

import (
	"errors"
	"net/netip"
)

// defaultGateway isn't implemented here; UPnP still works through SSDP.
func defaultGateway() (netip.Addr, error) {
	return netip.Addr{}, errors.New("finding the default gateway isn't supported on this system")
}
