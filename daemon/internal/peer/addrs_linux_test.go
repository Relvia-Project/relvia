// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"strings"
	"testing"
)

func TestParseIfInet6(t *testing.T) {
	got := parseIfInet6(strings.NewReader(`00000000000000000000000000000001 01 80 10 80       lo
20010db8000000000000000000000001 02 40 00 00     eth0
20010db8000000000000000000000002 02 40 00 01     eth0
20010db8000000000000000000000003 02 40 00 20     eth0
fe800000000000000000000000000001 02 40 20 80     eth0
junk
`))
	if len(got) != 2 || !got[ip("2001:db8::2")] || !got[ip("2001:db8::3")] {
		t.Errorf("got %v", got)
	}
}
