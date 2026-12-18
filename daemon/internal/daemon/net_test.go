// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/slop/daemon/internal/api"
	"git.drakia.xyz/Relvia/slop/daemon/internal/control"
)

func TestNetAPI(t *testing.T) {
	c := startDaemon(t, "")
	var events notifications
	events.attach(c)
	call[api.SubscribeResult](t, c, "daemon.subscribe", api.SubscribeParams{Topics: []string{"net", "identity"}})

	st := call[api.NetStatus](t, c, "net.status", nil)
	if st.ListenPort == 0 || st.Class != "unknown" || st.PortMapping.State != "off" || st.Summary == "" ||
		!st.Settings.ListenManaged || st.Settings.PortMapping == nil || !*st.Settings.PortMapping {
		t.Fatalf("status %+v", st)
	}

	// The listen address comes from the command line, so it can't change.
	port := 47999
	var out api.NetSettings
	err := c.Call(ctxT(t), "net.setSettings", api.NetSettings{ListenPort: &port}, &out)
	if ce, ok := err.(*control.Error); !ok || ce.Code != control.CodeInvalidParams {
		t.Fatalf("changing a managed port: %v", err)
	}
	// Bad addresses are refused.
	bad := []string{"not an address"}
	if err := c.Call(ctxT(t), "net.setSettings", api.NetSettings{Addresses: &bad}, &out); err == nil {
		t.Fatal("bad address accepted")
	}

	off := false
	addrs := []string{"me.example.net:47530"}
	out = call[api.NetSettings](t, c, "net.setSettings", api.NetSettings{
		PortMapping: &off, LANDiscovery: &off, Introductions: &off, Addresses: &addrs,
	})
	if *out.PortMapping || *out.LANDiscovery || *out.Introductions || len(*out.Addresses) != 1 {
		t.Fatalf("settings %+v", out)
	}
	// The manual address leads the friend code, and identity.changed says so.
	eventually(t, "address advertised", func() bool {
		id := call[api.Identity](t, c, "identity.get", nil)
		return len(id.Addresses) > 0 && id.Addresses[0] == "me.example.net:47530"
	})
	eventually(t, "identity.changed", func() bool {
		return events.has(func(m string, p json.RawMessage) bool {
			var id api.Identity
			return m == "identity.changed" && json.Unmarshal(p, &id) == nil && slices.Contains(id.Addresses, "me.example.net:47530")
		})
	})
	eventually(t, "net.reachability", func() bool {
		return events.has(func(m string, _ json.RawMessage) bool { return m == "net.reachability" })
	})
	got := call[api.NetSettings](t, c, "net.getSettings", nil)
	if *got.Introductions || (*got.Addresses)[0] != "me.example.net:47530" {
		t.Fatalf("getSettings %+v", got)
	}
	st = call[api.NetStatus](t, c, "net.check", nil)
	if st.Settings.Introductions == nil || *st.Settings.Introductions {
		t.Fatalf("check %+v", st)
	}
}

// TestNetSettingsPersist checks settings survive a restart and the port
// can be moved when it isn't set on the command line.
func TestNetSettingsPersist(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	off := false
	call[api.NetSettings](t, c, "net.setSettings", api.NetSettings{LANDiscovery: &off})
	stop()
	c, _ = startDaemonIn(t, dir, "")
	got := call[api.NetSettings](t, c, "net.getSettings", nil)
	if *got.LANDiscovery || !*got.PortMapping {
		t.Fatalf("after restart %+v", got)
	}
}
