// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/portmap"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// Settings kept in the database once changed from the GUI or CLI; until
// then the config file's [peer] section applies.
const (
	settingNetListen        = "net.listen"
	settingNetPortMapping   = "net.portMapping"
	settingNetLANDiscovery  = "net.lanDiscovery"
	settingNetIntroductions = "net.introductions"
	settingNetAddresses     = "net.addresses"
	settingNetSTUN          = "net.stun"
	settingNetSTUNServers   = "net.stunServers"
	settingNetRelay         = "net.relay"
	settingNetRelayLimit    = "net.relayLimit"
)

// maxSTUNServers is how many STUN servers may be listed.
const maxSTUNServers = 8

// unreachableAfter is how many failed attempts in a row make an offline
// friend count as unreachable in net.status.
const unreachableAfter = 3

type netSettings struct {
	listen        string
	managed       bool // set by --peer-listen
	addresses     []string
	portMapping   bool
	lanDiscovery  bool
	introductions bool
	stun          bool
	stunServers   []string // nil: the defaults
	relay         bool
	relayLimit    int64 // bytes per second, 0: no cap
}

func boolSetting(ctx context.Context, db *store.Store, key string, def *bool) (bool, error) {
	v, ok, err := db.Setting(ctx, key)
	if err != nil {
		return false, err
	}
	if ok {
		return v == "true", nil
	}
	return def == nil || *def, nil
}

func loadNetSettings(ctx context.Context, db *store.Store, cfg config.PeerConfig, forced string) (netSettings, error) {
	var ns netSettings
	var err error
	switch v, ok, e := db.Setting(ctx, settingNetListen); {
	case e != nil:
		return ns, e
	case forced != "":
		ns.listen, ns.managed = forced, true
	case ok && v != "":
		ns.listen = v
	default:
		ns.listen = cfg.Listen
	}
	if ns.listen == "" {
		ns.listen = peer.DefaultListen
	}
	switch v, ok, e := db.Setting(ctx, settingNetAddresses); {
	case e != nil:
		return ns, e
	case ok:
		if err := json.Unmarshal([]byte(v), &ns.addresses); err != nil {
			ns.addresses = nil
		}
	default:
		ns.addresses = cfg.Addresses
	}
	if ns.portMapping, err = boolSetting(ctx, db, settingNetPortMapping, cfg.PortMapping); err != nil {
		return ns, err
	}
	if ns.lanDiscovery, err = boolSetting(ctx, db, settingNetLANDiscovery, cfg.LANDiscovery); err != nil {
		return ns, err
	}
	if ns.introductions, err = boolSetting(ctx, db, settingNetIntroductions, cfg.Introductions); err != nil {
		return ns, err
	}
	if ns.stun, err = boolSetting(ctx, db, settingNetSTUN, cfg.STUN); err != nil {
		return ns, err
	}
	switch v, ok, e := db.Setting(ctx, settingNetSTUNServers); {
	case e != nil:
		return ns, e
	case ok:
		if err := json.Unmarshal([]byte(v), &ns.stunServers); err != nil {
			ns.stunServers = nil
		}
	default:
		ns.stunServers = cfg.STUNServers
	}
	if len(ns.stunServers) == 0 {
		ns.stunServers = nil
	}
	// On by default, so friends who can't reach each other still connect;
	// the relay limit caps what it costs.
	if ns.relay, err = boolSetting(ctx, db, settingNetRelay, cfg.Relay); err != nil {
		return ns, err
	}
	ns.relayLimit = peer.DefaultRelayLimit
	if cfg.RelayLimit != nil {
		ns.relayLimit = max(*cfg.RelayLimit, 0)
	}
	switch v, ok, e := db.Setting(ctx, settingNetRelayLimit); {
	case e != nil:
		return ns, e
	case ok:
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			ns.relayLimit = n
		}
	}
	return ns, nil
}

// netsvc serves net.* and turns reachability changes into events.
type netsvc struct {
	db  *store.Store
	srv *control.Server
	fr  *friends

	mu       sync.Mutex
	settings netSettings
	lastIDs  []string       // advertised addresses last announced in identity.changed
	lastCode peer.CodeReach // how far they reach, as last announced there
	lastCls  string         // our class when friends were last refreshed
}

func (n *netsvc) register(srv *control.Server) {
	srv.Register("net.status", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return n.status(), nil
	})
	srv.Register("net.getSettings", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return n.apiSettings(), nil
	})
	srv.Register("net.setSettings", n.setSettings)
	srv.Register("net.check", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		n.fr.pm.CheckReachability()
		return n.status(), nil
	})
}

// reachabilityChanged broadcasts net.reachability, and identity.changed
// when the advertised addresses (and so the friend code) or how far they
// reach changed.
func (n *netsvc) reachabilityChanged() {
	st := n.status()
	code := n.fr.pm.CodeReach()
	n.srv.Broadcast("net.reachability", st)
	n.mu.Lock()
	changed := !slices.Equal(n.lastIDs, st.Addresses) || n.lastCode != code
	n.lastIDs, n.lastCode = slices.Clone(st.Addresses), code
	classChanged := n.lastCls != st.Class+"/"+st.Port
	n.lastCls = st.Class + "/" + st.Port
	n.mu.Unlock()
	if classChanged {
		// Why friends can't be reached depends on our class too.
		n.srv.Broadcast("friend.listChanged", struct{}{})
	}
	if changed {
		if id, err := n.fr.identity(); err == nil {
			n.srv.Broadcast("identity.changed", id)
		}
	}
}

func listenPort(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func (n *netsvc) apiSettings() api.NetSettings {
	n.mu.Lock()
	ns := n.settings
	n.mu.Unlock()
	port := listenPort(ns.listen)
	addrs := slices.Clone(ns.addresses)
	if addrs == nil {
		addrs = []string{}
	}
	servers := slices.Clone(ns.stunServers)
	if servers == nil {
		servers = slices.Clone(peer.DefaultSTUNServers)
	}
	return api.NetSettings{
		ListenPort: &port, ListenAddress: &ns.listen, ListenManaged: ns.managed,
		PortMapping: &ns.portMapping, LANDiscovery: &ns.lanDiscovery, Introductions: &ns.introductions,
		Addresses: &addrs, STUN: &ns.stun, STUNServers: &servers,
		Relay: &ns.relay, RelayLimit: &ns.relayLimit,
	}
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

func (n *netsvc) friendName(id identity.PeerID) string {
	if st, ok := n.fr.pm.Friend(id); ok {
		if st.Nickname != "" {
			return st.Nickname
		}
		return st.Name
	}
	return id.Fingerprint()
}

func (n *netsvc) status() api.NetStatus {
	pm := n.fr.pm
	r := pm.Reachability()
	out := api.NetStatus{
		ListenAddress: pm.ListenAddress(),
		Addresses:     pm.Addresses(),
		Class:         string(r.Class),
		Port:          string(r.Port),
		Symmetric:     r.Symmetric,
		CGNAT:         r.CGNAT,
		DoubleNAT:     r.DoubleNAT,
		External:      r.External,
		Observations:  []api.Observation{},
		Summary:       r.Summary,
		Explanation:   r.Explanation,
		Suggestions:   r.Suggestions,
		Settings:      n.apiSettings(),
	}
	if err := pm.ListenError(); err != nil {
		out.ListenError = err.Error()
	}
	out.ListenPort = listenPort(out.ListenAddress)
	if out.Addresses == nil {
		out.Addresses = []string{}
	}
	if out.External == nil {
		out.External = []string{}
	}
	if out.Suggestions == nil {
		out.Suggestions = []string{}
	}
	for _, o := range r.Observations {
		if o.Server != "" {
			out.Observations = append(out.Observations, api.Observation{
				Source: "stun", Server: o.Server, Name: o.Server, Address: o.Addr.String(), Outside: o.Outside,
			})
			continue
		}
		out.Observations = append(out.Observations, api.Observation{
			Source: "friend", Friend: o.Friend.String(), Name: n.friendName(o.Friend), Address: o.Addr.String(), Outside: o.Outside,
		})
	}
	sst := r.STUN
	out.STUN = api.STUNStatus{State: string(sst.State), Servers: sst.Servers, Answers: []api.STUNAnswer{},
		At: timeOrNil(sst.At), Error: sst.Error, Running: sst.Running}
	if out.STUN.Servers == nil {
		out.STUN.Servers = []string{}
	}
	for _, a := range sst.Results {
		ans := api.STUNAnswer{Server: a.Server, Error: a.Error}
		if a.Addr.IsValid() {
			ans.Address = a.Addr.String()
		}
		if a.Mapped.IsValid() {
			ans.Mapped = a.Mapped.String()
		}
		out.STUN.Answers = append(out.STUN.Answers, ans)
	}
	rs := r.Relay
	out.Relay = api.RelayStatus{Enabled: rs.Enabled, Limit: rs.Limit, Circuits: []api.RelayCircuit{}}
	for _, c := range rs.Circuits {
		out.Relay.Circuits = append(out.Relay.Circuits, api.RelayCircuit{
			From: c.From.String(), FromName: n.friendName(c.From),
			To: c.To.String(), ToName: n.friendName(c.To),
			Since: c.Since.UTC(), Bytes: c.Bytes,
		})
	}
	mp := r.Mapping
	out.PortMapping = api.PortMapping{State: string(mp.State), Protocol: string(mp.Protocol),
		Error: mp.Error, Expires: timeOrNil(mp.Expires)}
	if mp.State == "" {
		out.PortMapping.State = string(portmap.StateOff)
	}
	if mp.External.IsValid() && mp.External.Addr().IsValid() {
		out.PortMapping.External = mp.External.String()
	}
	if mp.RouterExternalIP.IsValid() {
		out.PortMapping.RouterExternalIP = mp.RouterExternalIP.String()
	}
	if mp.Gateway.IsValid() {
		out.PortMapping.Gateway = mp.Gateway.String()
	}
	db := r.DialBack
	out.PortTest = api.PortTest{State: string(db.State), Address: db.Address, At: timeOrNil(db.At),
		Error: db.Error, Running: db.Running}
	if out.PortTest.State == "" {
		out.PortTest.State = string(peer.PortUnknown)
	}
	if db.Friend != (identity.PeerID{}) {
		out.PortTest.Friend, out.PortTest.FriendName = db.Friend.String(), n.friendName(db.Friend)
	}
	for _, f := range pm.Friends() {
		if f.State != peer.Online && f.ReachFails >= unreachableAfter {
			out.UnreachableFriends++
		}
	}
	return out
}

func (n *netsvc) setSettings(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	var req api.NetSettings
	if err := control.DecodeParams(p, &req); err != nil {
		return nil, err
	}
	pm := n.fr.pm
	n.mu.Lock()
	cur := n.settings
	n.mu.Unlock()

	// Validate everything before changing anything.
	listen := cur.listen
	switch {
	case req.ListenAddress != nil:
		listen = *req.ListenAddress
	case req.ListenPort != nil:
		host, _, err := net.SplitHostPort(cur.listen)
		if err != nil {
			host = ""
		}
		listen = net.JoinHostPort(host, strconv.Itoa(*req.ListenPort))
	}
	if listen != cur.listen {
		if cur.managed {
			return nil, control.InvalidParams("the peer address is set on the daemon's command line (--peer-listen)")
		}
		if _, err := net.ResolveUDPAddr("udp", listen); err != nil {
			return nil, control.InvalidParams("invalid listen address %q: %v", listen, err)
		}
		if p := listenPort(listen); p < 1 || p > 65535 {
			return nil, control.InvalidParams("the port must be between 1 and 65535")
		}
	}
	var addrs []string
	if req.Addresses != nil {
		for _, a := range *req.Addresses {
			if _, err := identity.ParseAddress(a); err != nil {
				return nil, control.InvalidParams("invalid address %q: %v", a, err)
			}
			if !slices.Contains(addrs, a) {
				addrs = append(addrs, a)
			}
		}
		if len(addrs) > identity.MaxAddresses {
			return nil, control.InvalidParams("at most %d addresses", identity.MaxAddresses)
		}
	}
	var stunServers []string
	if req.STUNServers != nil {
		for _, s := range *req.STUNServers {
			host, port, err := net.SplitHostPort(s)
			if p, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || p < 1 || p > 65535 {
				return nil, control.InvalidParams("invalid STUN server %q: want host:port", s)
			}
			if !slices.Contains(stunServers, s) {
				stunServers = append(stunServers, s)
			}
		}
		if len(stunServers) > maxSTUNServers {
			return nil, control.InvalidParams("at most %d STUN servers", maxSTUNServers)
		}
	}
	if req.RelayLimit != nil && *req.RelayLimit < 0 {
		return nil, control.InvalidParams("the relay limit can't be negative")
	}

	// Everything is stored in one transaction before any of it is applied,
	// so a failure leaves both the stored and the running settings as they
	// were. A new port is the exception: binding it can fail, so it comes
	// first, and is undone if storing fails.
	save := map[string]string{}
	if listen != cur.listen {
		save[settingNetListen] = listen
	}
	bools := []struct {
		v     *bool
		key   string
		dst   *bool
		apply func(bool)
	}{
		{req.PortMapping, settingNetPortMapping, &cur.portMapping, pm.SetPortMapping},
		{req.LANDiscovery, settingNetLANDiscovery, &cur.lanDiscovery, pm.SetLANDiscovery},
		{req.Introductions, settingNetIntroductions, &cur.introductions, pm.SetIntroductions},
		{req.STUN, settingNetSTUN, &cur.stun, pm.SetSTUN},
		{req.Relay, settingNetRelay, &cur.relay, pm.SetRelay},
	}
	for _, b := range bools {
		if b.v != nil {
			save[b.key] = strconv.FormatBool(*b.v)
		}
	}
	if req.STUNServers != nil {
		b, _ := json.Marshal(stunServers)
		if stunServers == nil {
			b = []byte("[]")
		}
		save[settingNetSTUNServers] = string(b)
	}
	if req.RelayLimit != nil {
		save[settingNetRelayLimit] = strconv.FormatInt(*req.RelayLimit, 10)
	}
	if req.Addresses != nil {
		b, _ := json.Marshal(addrs)
		if addrs == nil {
			b = []byte("[]")
		}
		save[settingNetAddresses] = string(b)
	}

	if listen != cur.listen {
		if err := pm.Rebind(listen); err != nil {
			return nil, control.InvalidParams("can't use %s: %v", listen, err)
		}
	}
	if err := n.db.SetSettings(ctx, save); err != nil {
		if listen != cur.listen {
			_ = pm.Rebind(cur.listen) // best effort; the error below is what matters
		}
		return nil, err
	}
	cur.listen = listen
	setBool := func(i int) {
		if b := bools[i]; b.v != nil && *b.dst != *b.v {
			*b.dst = *b.v
			b.apply(*b.v)
		}
	}
	setBool(0) // port mapping
	setBool(1) // LAN discovery
	setBool(2) // introductions
	// The servers before STUN itself, and the relay limit before relaying,
	// so neither starts with the old value.
	if req.STUNServers != nil && !slices.Equal(cur.stunServers, stunServers) {
		cur.stunServers = stunServers
		pm.SetSTUNServers(stunServers)
	}
	setBool(3) // STUN
	if req.RelayLimit != nil && cur.relayLimit != *req.RelayLimit {
		cur.relayLimit = *req.RelayLimit
		pm.SetRelayLimit(cur.relayLimit)
	}
	setBool(4) // relay
	if req.Addresses != nil {
		cur.addresses = addrs
		pm.SetAddresses(addrs)
	}
	n.mu.Lock()
	n.settings = cur
	n.mu.Unlock()
	out := n.apiSettings()
	n.srv.Broadcast("net.settingsChanged", out)
	return out, nil
}

// String forms for logs.
func (ns netSettings) String() string {
	return fmt.Sprintf("listen=%s mapping=%v lan=%v intros=%v stun=%v %v relay=%v limit=%d addresses=%v",
		ns.listen, ns.portMapping, ns.lanDiscovery, ns.introductions, ns.stun, ns.stunServers, ns.relay, ns.relayLimit, ns.addresses)
}
