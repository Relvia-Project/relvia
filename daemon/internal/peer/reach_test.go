// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/portmap"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

func ap(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }
func ip(s string) netip.Addr     { return netip.MustParseAddr(s) }

func obs(addrs ...string) []Observation {
	var out []Observation
	for i, a := range addrs {
		var id identity.PeerID
		id[0] = byte(i + 1)
		p := ap(a)
		out = append(out, Observation{Friend: id, Addr: p, Outside: isPublicAddr(p.Addr())})
	}
	return out
}

func TestClassify(t *testing.T) {
	local := map[netip.Addr]bool{ip("192.168.1.20"): true}
	publicLocal := map[netip.Addr]bool{ip("203.0.113.7"): true}
	mapped := portmap.Status{State: portmap.StateMapped, Protocol: portmap.UPnP,
		External: ap("203.0.113.9:47530"), RouterExternalIP: ip("203.0.113.9")}
	// Behind a router, with a public IPv6 address as most connections have.
	dual := map[netip.Addr]bool{ip("192.168.1.20"): true, ip("2001:db8::20"): true}
	const own6 = "[2001:db8::20]:47530"
	cgnatRouter := portmap.Status{State: portmap.StateFailed, RouterExternalIP: ip("100.70.1.2")}
	tests := []struct {
		name      string
		in        classInput
		class     Class
		port      PortState
		external  []string
		symmetric bool
	}{
		{name: "nobody to ask", in: classInput{local: local}, class: ClassUnknown, port: PortUnknown},
		{name: "only LAN friends", in: classInput{local: local, obs: obs("192.168.1.30:47530")},
			class: ClassUnknown, port: PortUnknown},
		{name: "public address", in: classInput{local: publicLocal, obs: obs("203.0.113.7:47530")},
			class: ClassPublic, port: PortUnknown, external: []string{"203.0.113.7:47530"}},
		{name: "public but firewalled", in: classInput{local: publicLocal, obs: obs("203.0.113.7:47530"),
			dialBack: DialBack{State: PortClosed}}, class: ClassPublic, port: PortClosed},
		{name: "NAT, one friend", in: classInput{local: local, obs: obs("198.51.100.4:6000")},
			class: ClassNAT, port: PortUnknown, external: []string{"198.51.100.4:6000"}},
		{name: "NAT, friends agree", in: classInput{local: local,
			obs:      obs("198.51.100.4:6000", "198.51.100.4:6000", "192.168.1.30:47530"),
			dialBack: DialBack{State: PortClosed}}, class: ClassNAT, port: PortClosed,
			external: []string{"198.51.100.4:6000"}},
		{name: "symmetric", in: classInput{local: local, obs: obs("198.51.100.4:6000", "198.51.100.4:6001")},
			class: ClassSymmetric, port: PortUnknown, symmetric: true},
		{name: "forwarded by hand", in: classInput{local: local, obs: obs("198.51.100.4:47530"),
			dialBack: DialBack{State: PortOpen}}, class: ClassPublic, port: PortOpen},
		{name: "mapped, untested", in: classInput{local: local, mapping: mapped},
			class: ClassMapped, port: PortMapped, external: []string{"203.0.113.9:47530"}},
		{name: "mapped and confirmed", in: classInput{local: local, mapping: mapped,
			obs: obs("203.0.113.9:47530"), dialBack: DialBack{State: PortMapped}},
			class: ClassMapped, port: PortMapped, external: []string{"203.0.113.9:47530"}},
		{name: "mapped but blocked", in: classInput{local: local, mapping: mapped,
			obs: obs("203.0.113.9:47530"), dialBack: DialBack{State: PortClosed}},
			class: ClassMapped, port: PortClosed},
		{name: "CGNAT router address", in: classInput{local: local, obs: obs("198.51.100.4:6000"),
			mapping: portmap.Status{State: portmap.StateMapped, RouterExternalIP: ip("100.70.1.2"),
				External: ap("100.70.1.2:47530")}},
			class: ClassCGNAT, port: PortUnknown, external: []string{"198.51.100.4:6000"}},
		{name: "CGNAT without friends", in: classInput{local: local,
			mapping: portmap.Status{State: portmap.StateFailed, RouterExternalIP: ip("100.70.1.2")}},
			class: ClassCGNAT, port: PortUnknown},
		{name: "router address differs from what friends see", in: classInput{local: local,
			obs:     obs("198.51.100.4:6000"),
			mapping: portmap.Status{State: portmap.StateFailed, RouterExternalIP: ip("203.0.113.50")}},
			class: ClassCGNAT, port: PortUnknown},
		{name: "double NAT", in: classInput{local: local, obs: obs("198.51.100.4:6000"),
			mapping: portmap.Status{State: portmap.StateMapped, RouterExternalIP: ip("192.168.0.2"),
				External: ap("192.168.0.2:47530")}}, class: ClassCGNAT},
		// Being seen at our own IPv6 address isn't being reachable.
		{name: "IPv6 friend, IPv4 behind CGNAT", in: classInput{local: dual, obs: obs(own6), mapping: cgnatRouter},
			class: ClassCGNAT, port: PortUnknown, external: []string{own6}},
		{name: "IPv6 friend, IPv4 behind NAT", in: classInput{local: dual, obs: obs(own6, "198.51.100.4:6000")},
			class: ClassNAT, port: PortUnknown, external: []string{own6, "198.51.100.4:6000"}},
		{name: "IPv6 friend, IPv4 unknown", in: classInput{local: dual, obs: obs(own6)},
			class: ClassUnknown, port: PortUnknown, external: []string{own6}},
		// The router's address is IPv4, so it never matches an IPv6 one.
		{name: "IPv6 friend, public router address", in: classInput{local: dual, obs: obs(own6),
			mapping: portmap.Status{State: portmap.StateFailed, RouterExternalIP: ip("203.0.113.9")}},
			class: ClassUnknown, port: PortUnknown},
		{name: "IPv6 friend, IPv4 mapped", in: classInput{local: dual, obs: obs(own6), mapping: mapped},
			class: ClassMapped, port: PortMapped, external: []string{"203.0.113.9:47530", own6}},
		{name: "symmetric IPv4 keeps the IPv6 address", in: classInput{local: dual,
			obs: obs(own6, "198.51.100.4:6000", "198.51.100.4:6001")},
			class: ClassSymmetric, port: PortUnknown, external: []string{own6}, symmetric: true},
		{name: "IPv6 tested open", in: classInput{local: dual, obs: obs(own6), mapping: cgnatRouter,
			dialBack6: DialBack{State: PortOpen, Address: own6}}, class: ClassPublic, port: PortOpen},
		{name: "IPv6 tested closed", in: classInput{local: dual, obs: obs(own6, "198.51.100.4:6000"),
			dialBack6: DialBack{State: PortClosed, Address: own6}}, class: ClassNAT, port: PortUnknown},
		{name: "IPv6 open at an address we no longer have", in: classInput{local: dual,
			obs:       obs(own6, "198.51.100.4:6000"),
			dialBack6: DialBack{State: PortOpen, Address: "[2001:db8::99]:47530"}}, class: ClassNAT, port: PortUnknown},
		{name: "IPv4 open wins over IPv6", in: classInput{local: dual, obs: obs(own6), mapping: mapped,
			dialBack6: DialBack{State: PortOpen, Address: own6}}, class: ClassMapped, port: PortMapped},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.listenPort = 47530
			r := classify(tc.in)
			if r.Class != tc.class {
				t.Errorf("class %s, want %s", r.Class, tc.class)
			}
			if tc.port != "" && r.Port != tc.port {
				t.Errorf("port %s, want %s", r.Port, tc.port)
			}
			if tc.external != nil && strings.Join(r.External, ",") != strings.Join(tc.external, ",") {
				t.Errorf("external %v, want %v", r.External, tc.external)
			}
			if r.Symmetric != tc.symmetric {
				t.Errorf("symmetric %v", r.Symmetric)
			}
			r.explain("192.168.1.20")
			if r.Summary == "" || r.Explanation == "" {
				t.Errorf("no explanation: %+v", r)
			}
		})
	}
}

func TestUnreachableReason(t *testing.T) {
	cg := Reachability{Class: ClassCGNAT, Port: PortUnknown, ListenPort: 47530}
	nat := Reachability{Class: ClassNAT, Port: PortClosed, ListenPort: 47530}
	open := Reachability{Class: ClassMapped, Port: PortMapped, ListenPort: 47530}
	for _, tc := range []struct {
		ours        Reachability
		class       Class
		port        PortState
		noAddr      bool
		tried, made bool
		want        string
	}{
		{ours: cg, class: ClassCGNAT, want: "Both of you are behind carrier-grade NAT"},
		{ours: cg, class: ClassSymmetric, want: "they are behind a symmetric NAT"},
		{ours: nat, class: ClassCGNAT, want: "Opening UDP port 47530"},
		{ours: cg, class: ClassNAT, port: PortClosed, want: "They could open their port"},
		{ours: nat, class: ClassNAT, port: PortClosed, tried: true, want: "none who is online could"},
		{ours: nat, class: ClassUnknown, noAddr: true, want: "No address is known"},
		{ours: open, class: ClassCGNAT, want: ""},
		{ours: cg, class: ClassMapped, port: PortMapped, want: ""},
	} {
		got := unreachableReason(tc.ours, tc.class, tc.port, tc.noAddr, tc.tried, tc.made)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s/%s vs %s: %q, want %q", tc.ours.Class, tc.ours.Port, tc.class, got, tc.want)
		}
	}
}

func TestBeacon(t *testing.T) {
	id, _ := identity.Generate()
	other, _ := identity.Generate()
	b := makeBeacon(id.Public, 47530)
	port, nonce, tag, ok := parseBeacon(b)
	if !ok || port != 47530 || beaconTag(id.Public, nonce) != tag || beaconTag(other.Public, nonce) == tag {
		t.Fatal("beacon doesn't verify")
	}
	if b2 := makeBeacon(id.Public, 47530); string(b2[6:]) == string(b[6:]) {
		t.Fatal("beacons repeat")
	}
	if _, _, _, ok := parseBeacon(b[:len(b)-1]); ok {
		t.Fatal("short beacon accepted")
	}
}

// loopbackPublic makes loopback addresses count as "outside" and gives the
// node no interface addresses, so friends on 127.0.0.1 look like friends on
// the internet and the node like one behind NAT.
func loopbackPublic(o *Options) {
	o.isPublic = func(a netip.Addr) bool { return a.IsLoopback() || isPublicAddr(a) }
	o.localAddrs = func() []localAddr { return nil }
}

func online(a, b *node) bool { return a.state(b).State == Online && b.state(a).State == Online }

func TestDialBackAndReachability(t *testing.T) {
	a := newNodeWith(t, "Alice", false, loopbackPublic)
	b := newNodeWith(t, "Bob", false, loopbackPublic)
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool { return online(a, b) })
	// Bob sees Alice at her socket's address; she asks him to dial it from
	// a fresh socket, which reaches her.
	waitFor(t, "port test", 15*time.Second, func() bool {
		r := a.m.Reachability()
		return r.DialBack.State == PortOpen && r.Class == ClassPublic
	})
	r := a.m.Reachability()
	if r.DialBack.Friend != b.id.ID || r.DialBack.Address != a.m.ListenAddress() || len(r.External) == 0 {
		t.Fatalf("reachability %+v", r)
	}
	// Bob learns Alice's class over the control stream.
	waitFor(t, "class shared", 5*time.Second, func() bool {
		st := b.state(a)
		return st.Reach == ClassPublic && st.ReachPort == PortOpen
	})
	if f, _ := b.db.Friend(context.Background(), a.id.ID); f.ReachClass == 0 {
		t.Fatal("friend's class not saved")
	}
}

// TestDialBackHelper: the port is tested per IP version, and only by a
// friend who sees us at the address to test, since others can't dial it.
func TestDialBackHelper(t *testing.T) {
	const own4, own6 = "127.0.0.1:47530", "[2001:db8::20]:47530"
	if got, ok := dialBackTarget([]string{own6, own4}, true); !ok || got != ap(own4) {
		t.Errorf("IPv4 target %v %v", got, ok)
	}
	if got, ok := dialBackTarget([]string{own4, own6}, false); !ok || got != ap(own6) {
		t.Errorf("IPv6 target %v %v", got, ok)
	}
	if got, ok := dialBackTarget([]string{own6}, true); ok {
		t.Errorf("IPv4 target %v from an IPv6 address", got)
	}

	a := newNodeWith(t, "Alice", false, loopbackPublic)
	b := newNodeWith(t, "Bob", false, loopbackPublic)
	a.add(b)
	b.add(a)
	waitFor(t, "port test", 15*time.Second, func() bool {
		return a.m.Reachability().DialBack.State == PortOpen
	})
	// Bob, connected over IPv4, isn't asked about an IPv6 address.
	a.m.mu.Lock()
	a.m.reach.External, a.m.reachStale = []string{own6}, false
	a.m.dialBack6.wanted = true
	before := a.m.dialBack6
	a.m.mu.Unlock()
	a.m.maybeDialBackOver(&a.m.dialBack6, false)
	a.m.mu.Lock()
	defer a.m.mu.Unlock()
	if a.m.dialBack6 != before {
		t.Errorf("tested over IPv6: %+v", a.m.dialBack6)
	}
}

// TestDialBackWaitsForMapping: the port isn't tested while the router is
// being asked to open it, only once that is settled.
func TestDialBackWaitsForMapping(t *testing.T) {
	a := newNodeWith(t, "Alice", false, loopbackPublic)
	b := newNodeWith(t, "Bob", false, loopbackPublic)
	// Set by hand, because a node on loopback starts no mapper itself.
	answer := make(chan struct{})
	release := sync.OnceFunc(func() { close(answer) })
	t.Cleanup(release) // before the nodes stop, which waits for the mapper
	mapper := portmap.New(portmap.Options{NoUPnP: true, OnSettled: a.m.reachChanged,
		Gateway: func() (netip.Addr, error) { <-answer; return netip.Addr{}, errors.New("no router") }})
	a.m.mu.Lock()
	a.m.mapper = mapper
	mapper.Start(a.m.ctx)
	a.m.mu.Unlock()
	a.add(b)
	b.add(a)
	waitFor(t, "test waiting", 10*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		return a.m.dialBack.waiting
	})
	time.Sleep(2 * reachDebounce)
	a.m.mu.Lock()
	if a.m.dialBack.Running || !a.m.dialBack.At.IsZero() {
		t.Errorf("tested while mapping: %+v", a.m.dialBack)
	}
	a.m.mu.Unlock()
	if !a.m.Reachability().DialBack.Running {
		t.Error("a waiting test isn't shown as running")
	}
	release()
	waitFor(t, "port test", 10*time.Second, func() bool {
		return a.m.Reachability().DialBack.State == PortOpen
	})

	// Asked again at once, Bob would ignore us, so the test waits and the
	// last result stands.
	waitFor(t, "idle", 5*time.Second, func() bool { return !a.m.Reachability().DialBack.Running })
	a.m.CheckReachability()
	waitFor(t, "second test waiting", 5*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		return a.m.dialBack.waiting && !mapper.Busy()
	})
	time.Sleep(2 * reachDebounce)
	a.m.mu.Lock()
	if db := a.m.dialBack; db.Running || db.State != PortOpen {
		t.Errorf("asked again too soon: %+v", db)
	}
	a.m.mu.Unlock()

	// With Bob gone there's nothing to wait for, and clients hear of it.
	b.stop()
	waitFor(t, "told that nothing is waiting", 10*time.Second, func() bool {
		for {
			select {
			case ev := <-a.events:
				if ev.Kind == ReachabilityChanged && !a.m.Reachability().DialBack.Running {
					return true
				}
			default:
				return false
			}
		}
	})
}

// TestDialBackConnectionLost: a port test whose connection ends before the
// answer (as when both friends dialed, and the other connection was kept) is
// done again on the next one, not waited for and then left for minutes.
func TestDialBackConnectionLost(t *testing.T) {
	a := newNodeWith(t, "Alice", false, loopbackPublic)
	b := newNodeWith(t, "Bob", false, loopbackPublic)
	a.add(b)
	b.add(a)
	waitFor(t, "first test", 15*time.Second, func() bool {
		db := a.m.Reachability().DialBack
		return db.State == PortOpen && !db.Running
	})
	connected(t, a, b)

	// Ask again at once: Bob ignores that, so the test is still running
	// when the connection ends.
	a.m.mu.Lock()
	first := a.m.dialBack.At
	s := a.m.friends[b.id.ID].sess
	s.askedDialBack = time.Time{}
	a.m.dialBack.wanted = true
	a.m.mu.Unlock()
	a.m.reachChanged()
	running := func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		return a.m.dialBack.Running
	}
	waitFor(t, "second test", 5*time.Second, running)
	time.Sleep(100 * time.Millisecond)
	if !running() {
		t.Fatal("Bob answered")
	}
	s.close(codeDuplicate, "duplicate connection")
	waitFor(t, "test on the next connection", 15*time.Second, func() bool {
		db := a.m.Reachability().DialBack
		return db.State == PortOpen && db.At.After(first)
	})
}

// TestDialBackOverlap: a result from before the mapping or the network
// changed isn't recorded.
func TestDialBackOverlap(t *testing.T) {
	a := newNode(t, "Alice", false)
	closed := DialBack{State: PortClosed, Address: "203.0.113.9:47530", At: time.Now()}
	m := a.m
	start := func(v4 bool) (*portTest, netState) {
		m.mu.Lock()
		defer m.mu.Unlock()
		test := &m.dialBack
		if !v4 {
			test = &m.dialBack6
		}
		*test = portTest{DialBack: DialBack{State: PortUnknown, Running: true}}
		return test, m.netStateLocked(v4)
	}
	get := func(test *portTest) portTest {
		m.mu.Lock()
		defer m.mu.Unlock()
		return *test
	}

	test, before := start(true)
	m.dialBackDone(test, true, before, closed)
	if got := get(test); got.DialBack != closed || got.wanted {
		t.Errorf("undisturbed: %+v", got)
	}

	// The mapper goes away: IPv4 is tested again, IPv6 doesn't depend on it.
	mapper := portmap.New(portmap.Options{})
	setMapper := func(mp *portmap.Mapper) {
		m.mu.Lock()
		m.mapper = mp
		m.mu.Unlock()
	}
	setMapper(mapper)
	test, before = start(true)
	test6, before6 := start(false)
	setMapper(nil)
	m.dialBackDone(test, true, before, closed)
	m.dialBackDone(test6, false, before6, closed)
	if got := get(test); got.State != PortUnknown || got.Running || !got.wanted {
		t.Errorf("mapping changed: %+v", got)
	}
	if got := get(test6); got.DialBack != closed {
		t.Errorf("IPv6 with a mapping change: %+v", got)
	}

	// Another network: whatever runs there now is left alone.
	test, before = start(true)
	m.NetworkChanged("test")
	m.mu.Lock()
	test.Running = true
	m.mu.Unlock()
	m.dialBackDone(test, true, before, closed)
	if got := get(test); got.State != PortUnknown || !got.Running {
		t.Errorf("network changed: %+v", got)
	}

	// A mapping that opens the port makes an earlier "closed" obsolete.
	test, before = start(true)
	m.dialBackDone(test, true, before, closed)
	m.mu.Lock()
	m.setMappingLocked(portmap.Status{State: portmap.StateMapped, External: ap("203.0.113.9:47530")})
	m.mu.Unlock()
	if got := get(test); got.State != PortUnknown || !got.wanted {
		t.Errorf("newly mapped: %+v", got)
	}
}

func TestDialBackTargets(t *testing.T) {
	var in []*pb.Address
	for _, a := range []string{"192.0.2.1:47530", "198.51.100.2:47530", "192.0.2.1:0", "host.example:1",
		"192.0.2.1:1", "192.0.2.1:2", "192.0.2.1:3", "192.0.2.1:4"} {
		pa, err := identity.ParseAddress(a)
		if err != nil {
			pa = &pb.Address{Ip: []byte{192, 0, 2, 1}}
		}
		in = append(in, pa)
	}
	got := dialBackTargets("192.0.2.1:5555", in)
	// Only the requester's own IP, never port 0 or a host name, at most 4.
	want := []netip.AddrPort{ap("192.0.2.1:47530"), ap("192.0.2.1:1"), ap("192.0.2.1:2"), ap("192.0.2.1:3")}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}

// stripAddrs adds a friend without any address, so only LAN discovery or
// an introduction can connect them.
func (n *node) addNoAddr(other *node) {
	n.t.Helper()
	c := other.code()
	c.Addresses = nil
	if _, err := n.m.AddFriend(context.Background(), c, ""); err != nil {
		n.t.Fatal(err)
	}
}

func TestIntroduction(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNode(t, "Bob", false)
	c := newNode(t, "Carol", false)
	// Alice and Carol know each other's keys but not addresses; Bob knows
	// both.
	a.addNoAddr(c)
	c.addNoAddr(a)
	waitFor(t, "Alice gives up on Carol", 10*time.Second, func() bool { return a.state(c).LastError != "" })
	a.add(b)
	b.add(a)
	b.add(c)
	c.add(b)
	waitFor(t, "introduced", 20*time.Second, func() bool { return online(a, c) })
	sa, sc := a.state(c), c.state(a)
	if sa.Via != "introduced" && sc.Via != "introduced" {
		t.Fatalf("via %q / %q", sa.Via, sc.Via)
	}
	if by := sa.IntroducedBy; sa.Via == "introduced" && by != b.id.ID {
		t.Fatalf("introduced by %v", by)
	}
}

func TestIntroductionRefused(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNode(t, "Bob", false)
	c := newNodeWith(t, "Carol", false, func(o *Options) { o.Introductions = false })
	a.addNoAddr(c)
	c.addNoAddr(a)
	a.add(b)
	b.add(a)
	b.add(c)
	c.add(b)
	waitFor(t, "all online with Bob", 10*time.Second, func() bool { return online(a, b) && online(b, c) })
	waitFor(t, "introduction tried", 15*time.Second, func() bool {
		a.m.mu.Lock()
		defer a.m.mu.Unlock()
		f := a.m.friends[c.id.ID]
		return f.introTried && !f.introFound
	})
	if online(a, c) {
		t.Fatal("connected although Carol refuses introductions")
	}
	if fails := a.state(c).ReachFails; fails == 0 {
		t.Fatal("failure not counted")
	}
}

func TestLANDiscoveryBeacon(t *testing.T) {
	a := newNode(t, "Alice", false)
	c := newNode(t, "Carol", false)
	a.addNoAddr(c)
	c.addNoAddr(a)
	waitFor(t, "Carol gives up", 10*time.Second, func() bool { return c.state(a).LastError != "" })
	// A stranger's beacon and Carol's own are ignored.
	stranger, _ := identity.Generate()
	c.m.beaconReceived(makeBeacon(stranger.Public, 1), ip("127.0.0.1"))
	c.m.beaconReceived(makeBeacon(c.id.Public, 1), ip("127.0.0.1"))
	// Alice's beacon arrives from 127.0.0.1.
	port := netip.MustParseAddrPort(a.m.ListenAddress()).Port()
	c.m.beaconReceived(makeBeacon(a.id.Public, port), ip("127.0.0.1"))
	waitFor(t, "online via LAN", 10*time.Second, func() bool { return online(a, c) })
	if v := c.state(a).Via; v != "lan" {
		t.Fatalf("via %q", v)
	}
}

func TestRebind(t *testing.T) {
	a := newNode(t, "Alice", false)
	b := newNode(t, "Bob", false)
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool { return online(a, b) })
	old := a.m.ListenAddress()
	if err := a.m.Rebind("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if a.m.ListenAddress() == old {
		t.Fatal("still on the old port")
	}
	waitFor(t, "online again", 15*time.Second, func() bool { return online(a, b) })
	// Bob learns the new address.
	waitFor(t, "new address", 5*time.Second, func() bool {
		for _, ad := range b.state(a).Addresses {
			if ad == a.m.ListenAddress() {
				return true
			}
		}
		return false
	})
	// A port that's taken is refused and nothing changes.
	cur := a.m.ListenAddress()
	if err := a.m.Rebind(b.m.ListenAddress()); err == nil {
		t.Fatal("rebind to a taken port succeeded")
	}
	if a.m.ListenAddress() != cur {
		t.Fatal("failed rebind moved the port")
	}
}

// A node on a real interface starts port mapping and LAN discovery while
// starting up; that used to deadlock (the mapper reported "probing" back to
// the manager while the manager held its lock).
func TestStartWithPortMappingAndLAN(t *testing.T) {
	done := make(chan *node, 1)
	go func() {
		done <- newNodeWith(t, "a", false, func(o *Options) {
			o.Listen = "0.0.0.0:0"
			o.PortMapping = true
			o.LANDiscovery = true
			o.LANPort = 47599
			o.PortMap = portmap.Options{
				Gateway: func() (netip.Addr, error) { return netip.MustParseAddr("127.0.0.1"), nil },
				PMPPort: 9, // discard: nothing answers
				NoUPnP:  true,
			}
		})
	}()
	select {
	case n := <-done:
		r := n.m.Reachability()
		if r.Summary == "" {
			t.Fatalf("no summary: %+v", r)
		}
		n.stop()
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return")
	}
}
