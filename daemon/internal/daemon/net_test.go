// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/stun"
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

	// Listening on loopback, the daemon can't ask STUN servers, and clients
	// hear that it has stopped looking.
	eventually(t, "identity.changed: local", func() bool {
		return events.has(func(m string, p json.RawMessage) bool {
			var id api.Identity
			return m == "identity.changed" && json.Unmarshal(p, &id) == nil && id.CodeReach == "local"
		})
	})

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
			return m == "identity.changed" && json.Unmarshal(p, &id) == nil && slices.Contains(id.Addresses, "me.example.net:47530") &&
				id.CodeReach == "internet"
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

// refuseSetting makes the store of the daemon with its home in dir fail to
// write key, through a second connection to its database.
func refuseSetting(t *testing.T, dir, key string) {
	t.Helper()
	paths, err := config.ResolvePaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(paths.DataDir, "relvia.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, op := range []string{"INSERT", "UPDATE"} {
		if _, err := db.Exec(`CREATE TRIGGER refuse_` + op + ` BEFORE ` + op + ` ON settings
			WHEN NEW.key = '` + key + `' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
			t.Fatal(err)
		}
	}
}

// TestNetSettingsAtomic checks that a change which can't be stored in full
// changes nothing, stored or running.
func TestNetSettingsAtomic(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	before := call[api.NetSettings](t, c, "net.getSettings", nil)
	refuseSetting(t, dir, settingNetRelay)
	off, relay := false, !*before.Relay
	var out api.NetSettings
	if err := c.Call(ctxT(t), "net.setSettings", api.NetSettings{LANDiscovery: &off, Relay: &relay}, &out); err == nil {
		t.Fatal("no error")
	}
	if got := call[api.NetSettings](t, c, "net.getSettings", nil); !*got.LANDiscovery || *got.Relay != *before.Relay {
		t.Fatalf("running settings changed: %+v", got)
	}
	stop()
	c, _ = startDaemonIn(t, dir, "")
	if got := call[api.NetSettings](t, c, "net.getSettings", nil); !*got.LANDiscovery || *got.Relay != *before.Relay {
		t.Fatalf("stored settings changed: %+v", got)
	}
}

// TestNetSTUN covers the STUN settings and status, with a STUN server on
// loopback (the daemon listens on loopback in tests, so it never asks the
// default servers).
func TestNetSTUN(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	st := call[api.NetStatus](t, c, "net.status", nil)
	s := st.Settings
	if s.STUN == nil || !*s.STUN || s.STUNServers == nil || !slices.Equal(*s.STUNServers, peer.DefaultSTUNServers) {
		t.Fatalf("default settings %+v", s)
	}
	eventually(t, "STUN unavailable on loopback", func() bool {
		st := call[api.NetStatus](t, c, "net.status", nil)
		return st.STUN.State == "unavailable" && st.STUN.Error != "" && len(st.STUN.Answers) == 2
	})

	var out api.NetSettings
	for _, bad := range []string{"no-port", ":3478", "host:0", "host:http"} {
		list := []string{bad}
		if err := c.Call(ctxT(t), "net.setSettings", api.NetSettings{STUNServers: &list}, &out); err == nil {
			t.Errorf("STUN server %q accepted", bad)
		}
	}

	srv, err := stun.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve()
	list := []string{srv.Addr().String()}
	out = call[api.NetSettings](t, c, "net.setSettings", api.NetSettings{STUNServers: &list})
	if !slices.Equal(*out.STUNServers, list) {
		t.Fatalf("servers %v", *out.STUNServers)
	}
	eventually(t, "STUN answer", func() bool {
		st := call[api.NetStatus](t, c, "net.status", nil)
		return st.STUN.State == "ok" && len(st.STUN.Answers) == 1 && st.STUN.Answers[0].Mapped == st.ListenAddress &&
			slices.ContainsFunc(st.Observations, func(o api.Observation) bool { return o.Source == "stun" && o.Server == list[0] })
	})

	off := false
	out = call[api.NetSettings](t, c, "net.setSettings", api.NetSettings{STUN: &off})
	if *out.STUN {
		t.Fatal("still on")
	}
	eventually(t, "STUN off", func() bool {
		st := call[api.NetStatus](t, c, "net.status", nil)
		return st.STUN.State == "off" && len(st.Observations) == 0
	})
	stop()

	// Off, and the server list, survive a restart.
	c, _ = startDaemonIn(t, dir, "")
	got := call[api.NetSettings](t, c, "net.getSettings", nil)
	if *got.STUN || !slices.Equal(*got.STUNServers, list) {
		t.Fatalf("after restart %+v", got)
	}
	if st := call[api.NetStatus](t, c, "net.status", nil); st.STUN.State != "off" {
		t.Fatalf("STUN %+v after restart", st.STUN)
	}
	// An empty list restores the defaults.
	empty := []string{}
	got = call[api.NetSettings](t, c, "net.setSettings", api.NetSettings{STUNServers: &empty})
	if !slices.Equal(*got.STUNServers, peer.DefaultSTUNServers) {
		t.Fatalf("defaults %v", *got.STUNServers)
	}
}

// TestNetRelay covers the relay settings: on by default, a negative cap
// refused, both kept across a restart and shown in net.status.
func TestNetRelay(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	st := call[api.NetStatus](t, c, "net.status", nil)
	if s := st.Settings; s.Relay == nil || !*s.Relay || s.RelayLimit == nil || *s.RelayLimit != peer.DefaultRelayLimit {
		t.Fatalf("default settings %+v", s)
	}
	if !st.Relay.Enabled || st.Relay.Limit != peer.DefaultRelayLimit || st.Relay.Circuits == nil {
		t.Fatalf("default status %+v", st.Relay)
	}
	var out api.NetSettings
	neg := int64(-1)
	if err := c.Call(ctxT(t), "net.setSettings", api.NetSettings{RelayLimit: &neg}, &out); err == nil {
		t.Fatal("negative relay limit accepted")
	}
	off, limit := false, int64(256<<10)
	out = call[api.NetSettings](t, c, "net.setSettings", api.NetSettings{Relay: &off, RelayLimit: &limit})
	if *out.Relay || *out.RelayLimit != limit {
		t.Fatalf("settings %+v", out)
	}
	st = call[api.NetStatus](t, c, "net.status", nil)
	if st.Relay.Enabled || st.Relay.Limit != limit {
		t.Fatalf("status %+v", st.Relay)
	}
	stop()
	c, _ = startDaemonIn(t, dir, "")
	got := call[api.NetSettings](t, c, "net.getSettings", nil)
	if *got.Relay || *got.RelayLimit != limit {
		t.Fatalf("after restart %+v", got)
	}
}
