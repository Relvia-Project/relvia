// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"net/netip"
	"testing"
)

// TestPickDialAddr: a dual-stack socket takes the first address; one bound
// to a single IP version takes the first of that version.
func TestPickDialAddr(t *testing.T) {
	v6, v4, mapped := netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("192.0.2.1"),
		netip.MustParseAddr("::ffff:192.0.2.2")
	for _, c := range []struct {
		local string
		ips   []netip.Addr
		want  netip.Addr // invalid: none
	}{
		{"::", []netip.Addr{v6, v4}, v6},
		{"", []netip.Addr{v6, v4}, v6},
		{"127.0.0.1", []netip.Addr{v6, v4}, v4},
		{"0.0.0.0", []netip.Addr{v6, v4}, v4},
		{"::ffff:127.0.0.1", []netip.Addr{v6, mapped}, mapped.Unmap()},
		{"::1", []netip.Addr{v4, v6}, v6},
		{"127.0.0.1", []netip.Addr{v6}, netip.Addr{}},
	} {
		var local netip.Addr
		if c.local != "" {
			local = netip.MustParseAddr(c.local)
		}
		got, ok := pickDialAddr(c.ips, local)
		if ok != c.want.IsValid() || got != c.want {
			t.Errorf("local %q, %v: got %v %v, want %v", c.local, c.ips, got, ok, c.want)
		}
	}
}
