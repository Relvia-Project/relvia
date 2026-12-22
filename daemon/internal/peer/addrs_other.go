// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !linux && !windows

package peer

import "net/netip"

// temporaryAddrs isn't implemented here: every address counts as lasting.
func temporaryAddrs() map[netip.Addr]bool { return nil }
