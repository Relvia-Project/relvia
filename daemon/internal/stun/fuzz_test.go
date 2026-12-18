// SPDX-License-Identifier: GPL-3.0-or-later

package stun

import (
	"net/netip"
	"testing"
)

// FuzzParseResponse feeds UDP packets (from STUN servers, or anyone who
// sends to our port) to ParseResponse.
func FuzzParseResponse(f *testing.F) {
	id, req := NewRequest()
	f.Add(Response(id, netip.MustParseAddrPort("192.0.2.1:47530")))
	f.Add(Response(id, netip.MustParseAddrPort("[2001:db8::1]:47530")))
	f.Add(req)
	f.Fuzz(func(t *testing.T, b []byte) {
		addr, err := ParseResponse(b)
		if err == nil && !addr.IsValid() {
			t.Fatal("accepted a response without a valid address")
		}
	})
}
