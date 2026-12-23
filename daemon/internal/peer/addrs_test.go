// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"fmt"
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

func TestVirtualInterface(t *testing.T) {
	for name, want := range map[string]bool{
		"docker0": true, "docker_gwbridge": true, "br-0123456789ab": true, "veth12ab34c": true,
		"virbr0": true, "vboxnet0": true, "vmnet8": true, "vEthernet (WSL (Hyper-V firewall))": true,
		"vEthernet (Default Switch)": true, "VirtualBox Host-Only Network": true,
		"VMware Network Adapter VMnet8": true,
		// Real ones, and VPNs that friends may share.
		"eth0": false, "br0": false, "br-lan": false, "vmbr0": false, "bond0": false, "wlan0": false,
		"Ethernet 6": false, "Wi-Fi": false, "tailscale0": false, "wg0": false, "ztabcdef12": false,
	} {
		if got := virtualInterface(name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}

// TestAdvertisedSelection: a NAS with many Docker networks and privacy
// addresses lists what leads to it, and nothing else.
func TestAdvertisedSelection(t *testing.T) {
	any6 := ap("[::]:47530")
	local := []localAddr{
		{ip: ip("fe80::1")},
		{ip: ip("2001:db8:0:1::aaaa"), temporary: true},
		{ip: ip("2001:db8:0:1::1")},
		{ip: ip("2001:db8:0:1::2")},
		{ip: ip("2001:db8:0:2::bbbb"), temporary: true}, // all there is in its network
		{ip: ip("fd00::1")},
		{ip: ip("100.70.0.1")},
		{ip: ip("192.168.1.20")},
	}
	for i := range 20 {
		local = append(local, localAddr{ip: ip(fmt.Sprintf("172.%d.0.1", 17+i)), virtual: true})
	}
	want := []string{"192.168.1.20:47530", "100.70.0.1:47530", "[2001:db8:0:1::1]:47530",
		"[2001:db8:0:2::bbbb]:47530", "[fd00::1]:47530"}
	if got := advertisedAddresses(any6, nil, nil, local); !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}

	// Private IPv4 addresses we can't tell are useless don't push out IPv6.
	local = []localAddr{{ip: ip("2001:db8::1")}}
	for i := range 20 {
		local = append(local, localAddr{ip: ip(fmt.Sprintf("10.0.%d.1", i))})
	}
	got := advertisedAddresses(any6, nil, nil, local)
	if len(got) != identity.MaxAddresses || got[0] != "10.0.0.1:47530" || got[maxLeadingPrivate] != "[2001:db8::1]:47530" {
		t.Errorf("got %v", got)
	}
}

// TestInterfaceAddrsRouted: the address we reach the internet from is never
// taken for a virtual one, whatever this computer's interfaces are called.
func TestInterfaceAddrsRouted(t *testing.T) {
	local := interfaceAddrs()
	for _, r := range routedAddrs() {
		i := slices.IndexFunc(local, func(a localAddr) bool { return a.ip == r })
		if i >= 0 && local[i].virtual {
			t.Error("the routed address counts as virtual")
		}
	}
}

func TestCodeReach(t *testing.T) {
	const lan, ula, v4, v6, name = "192.168.1.5:47530", "[fd00::1]:47530", "5.5.5.5:47530", "[2a00::1]:47530", "me.example.net:47530"
	for _, tc := range []struct {
		addrs     []string
		searching bool
		want      CodeReach
	}{
		{nil, false, CodeLocal},
		{nil, true, CodeSearching},
		{[]string{lan, ula}, true, CodeSearching},
		{[]string{lan, ula}, false, CodeLocal},
		{[]string{"100.64.0.9:47530"}, false, CodeLocal}, // carrier-grade NAT
		{[]string{lan, v4}, true, CodeInternet},
		{[]string{name, lan}, true, CodeInternet},
		{[]string{lan, v6}, true, CodeSearching}, // the IPv4 address may still come
		{[]string{lan, v6}, false, CodeInternet},
	} {
		if got := codeReach(tc.addrs, isPublicAddr, tc.searching); got != tc.want {
			t.Errorf("%v, searching %v: %s, want %s", tc.addrs, tc.searching, got, tc.want)
		}
	}
}
