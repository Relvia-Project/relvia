// SPDX-License-Identifier: GPL-3.0-or-later

package winsvc

import "testing"

// TestServiceSID checks the derivation against SIDs Windows reports
// (sc showsid <name>).
func TestServiceSID(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"TrustedInstaller", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"},
		{"Relvia", "S-1-5-80-3366163231-351742102-150173195-3324040271-3385405"},
		// Case doesn't matter.
		{"trustedinstaller", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"},
	} {
		if got := ServiceSID(tc.name); got != tc.want {
			t.Errorf("ServiceSID(%q) = %s, want %s", tc.name, got, tc.want)
		}
	}
}
