// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/portmap"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/stun"
)

func stunObs(server, addr string) Observation {
	p := ap(addr)
	return Observation{Server: server, Name: server, Addr: p, Outside: isPublicAddr(p.Addr())}
}

func TestClassifyWithSTUN(t *testing.T) {
	local := map[netip.Addr]bool{ip("192.168.1.20"): true}
	publicLocal := map[netip.Addr]bool{ip("203.0.113.7"): true}
	for _, tc := range []struct {
		name      string
		in        classInput
		class     Class
		external  []string
		symmetric bool
		cgnat     bool
		seen      string
	}{
		{name: "NAT before any friend",
			in:    classInput{local: local, obs: []Observation{stunObs("s1", "198.51.100.4:47530"), stunObs("s2", "198.51.100.4:47530")}},
			class: ClassNAT, external: []string{"198.51.100.4:47530"}, seen: "by STUN (s1) and STUN (s2)"},
		{name: "symmetric before any friend",
			in:    classInput{local: local, obs: []Observation{stunObs("s1", "198.51.100.4:6000"), stunObs("s2", "198.51.100.4:6001")}},
			class: ClassSymmetric, symmetric: true, seen: "6000 by STUN (s1); at 198.51.100.4:6001 by STUN (s2)"},
		// Not made at the same time: the NAT may have moved the mapping
		// since STUN saw it. Both addresses are worth a try.
		{name: "STUN and a friend disagree",
			in:    classInput{local: local, obs: append(obs("198.51.100.4:6002"), stunObs("s1", "198.51.100.4:6000"))},
			class: ClassNAT, external: []string{"198.51.100.4:6002", "198.51.100.4:6000"},
			seen: "6002 by"},
		{name: "two friends disagree",
			in: classInput{local: local, obs: append(obs("198.51.100.4:6002", "198.51.100.4:6003"),
				stunObs("s1", "198.51.100.4:6000"))},
			class: ClassSymmetric, symmetric: true},
		{name: "probably public",
			in:    classInput{local: publicLocal, obs: []Observation{stunObs("s1", "203.0.113.7:47530")}},
			class: ClassPublic, external: []string{"203.0.113.7:47530"}},
		{name: "router address differs from STUN's",
			in: classInput{local: local, obs: []Observation{stunObs("s1", "198.51.100.4:47530")},
				mapping: portmap.Status{State: portmap.StateFailed, RouterExternalIP: ip("203.0.113.50")}},
			class: ClassCGNAT, cgnat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.listenPort = 47530
			r := classify(tc.in)
			if r.Class != tc.class || r.Symmetric != tc.symmetric || r.CGNAT != tc.cgnat {
				t.Errorf("class %s symmetric %v cgnat %v", r.Class, r.Symmetric, r.CGNAT)
			}
			if r.Port != PortUnknown {
				t.Errorf("STUN can't test the port, got %s", r.Port)
			}
			if tc.external != nil && !slices.Equal(r.External, tc.external) {
				t.Errorf("external %v, want %v", r.External, tc.external)
			}
			if tc.symmetric && len(r.External) != 0 {
				t.Errorf("symmetric NAT advertises %v", r.External)
			}
			r.explain("")
			if !strings.Contains(r.Explanation, tc.seen) {
				t.Errorf("explanation %q lacks %q", r.Explanation, tc.seen)
			}
		})
	}
}

func TestResolveSTUN(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		server, bind, want string
	}{
		{"192.0.2.1:3478", "0.0.0.0:47530", "192.0.2.1:3478"},
		{"192.0.2.1:3478", "[::]:47530", "192.0.2.1:3478"},
		{"[2001:db8::1]:3478", "[::]:47530", "[2001:db8::1]:3478"},
		{"[2001:db8::1]:3478", "0.0.0.0:47530", ""},
		{"192.0.2.1:3478", "[2001:db8::2]:47530", ""},
		{"192.0.2.1:3478", "127.0.0.1:47530", ""},
		{"stun.example.com:3478", "127.0.0.1:47530", ""},
		{"127.0.0.1:3478", "127.0.0.1:47530", "127.0.0.1:3478"},
		{"127.0.0.1:3478", "0.0.0.0:47530", ""},
		{"localhost:3478", "127.0.0.1:47530", "127.0.0.1:3478"},
		{"no-port", "0.0.0.0:47530", ""},
	} {
		got, err := resolveSTUN(ctx, tc.server, ap(tc.bind))
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s from %s: got %v", tc.server, tc.bind, got)
			}
		} else if err != nil || got.String() != tc.want {
			t.Errorf("%s from %s: %v %v, want %s", tc.server, tc.bind, got, err, tc.want)
		}
	}
}

// fakeSTUN is a STUN server counting the requests it answers.
type fakeSTUN struct {
	*stun.Server
	requests atomic.Int32
}

func newFakeSTUN(t *testing.T, portShift uint16) *fakeSTUN {
	t.Helper()
	s, err := stun.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSTUN{Server: s}
	s.Map = func(a netip.AddrPort) netip.AddrPort {
		f.requests.Add(1)
		return netip.AddrPortFrom(a.Addr(), a.Port()+portShift)
	}
	go s.Serve()
	t.Cleanup(func() { s.Close() })
	return f
}

func withSTUN(servers ...*fakeSTUN) func(*Options) {
	return func(o *Options) {
		loopbackPublic(o)
		o.STUN = true
		o.STUNServers = nil
		for _, s := range servers {
			o.STUNServers = append(o.STUNServers, s.Addr().String())
		}
	}
}

// With no friends at all, STUN on the peer socket tells a node its class
// and puts its external address in the friend code. QUIC keeps working on
// the same socket.
func TestSTUNBeforeAnyFriend(t *testing.T) {
	s1, s2 := newFakeSTUN(t, 0), newFakeSTUN(t, 0)
	a := newNodeWith(t, "Alice", false, withSTUN(s1, s2))
	listen := a.m.ListenAddress()
	waitFor(t, "STUN class", 10*time.Second, func() bool {
		r := a.m.Reachability()
		return r.Class == ClassNAT && r.STUN.State == STUNOK && !r.STUN.Running
	})
	r := a.m.Reachability()
	if len(r.STUN.Results) != 2 || r.STUN.Results[0].Mapped.String() != listen || r.Port != PortUnknown {
		t.Fatalf("STUN %+v port %s (listening at %s)", r.STUN, r.Port, listen)
	}
	if !slices.Contains(a.m.Addresses(), listen) || !strings.Contains(r.Explanation, "by STUN") {
		t.Fatalf("addresses %v, explanation %q", a.m.Addresses(), r.Explanation)
	}

	// A friend connects over the same socket, and STUN still works.
	b := newNodeWith(t, "Bob", false, loopbackPublic)
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool { return online(a, b) })
	before := s1.requests.Load()
	a.m.NetworkChanged("test")
	waitFor(t, "STUN again", 10*time.Second, func() bool {
		st := a.m.STUN()
		return s1.requests.Load() > before && st.State == STUNOK && len(st.Results) == 2 && !st.Running
	})
	if !online(a, b) {
		t.Fatal("STUN disturbed the friend's connection")
	}
}

func TestSTUNSymmetric(t *testing.T) {
	s1, s2 := newFakeSTUN(t, 0), newFakeSTUN(t, 7)
	a := newNodeWith(t, "Alice", false, withSTUN(s1, s2))
	waitFor(t, "symmetric", 10*time.Second, func() bool {
		r := a.m.Reachability()
		return r.Class == ClassSymmetric && r.Symmetric
	})
	for _, addr := range a.m.Addresses() {
		if addr != a.m.ListenAddress() && strings.HasPrefix(addr, "127.0.0.1:") {
			t.Fatalf("a symmetric NAT's address was advertised: %v", a.m.Addresses())
		}
	}
}

func TestSTUNOffStopsQueries(t *testing.T) {
	s1 := newFakeSTUN(t, 0)
	a := newNodeWith(t, "Alice", false, withSTUN(s1))
	waitFor(t, "STUN", 10*time.Second, func() bool { return a.m.STUN().State == STUNOK })
	a.m.SetSTUN(false)
	waitFor(t, "forgotten", 5*time.Second, func() bool {
		r := a.m.Reachability()
		return r.STUN.State == STUNOff && r.Class == ClassUnknown
	})
	n := s1.requests.Load()
	a.m.NetworkChanged("test")
	if err := a.m.Rebind("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * stunResend)
	if got := s1.requests.Load(); got != n {
		t.Fatalf("%d STUN requests after switching it off", got-n)
	}

	// On again, with a server that doesn't answer first: the state says so.
	dead := newFakeSTUN(t, 0)
	deadAddr := dead.Addr().String()
	dead.Close()
	a.m.SetSTUNServers([]string{deadAddr, s1.Addr().String()})
	a.m.SetSTUN(true)
	waitFor(t, "back on", 10*time.Second, func() bool {
		st := a.m.STUN()
		return st.State == STUNOK && len(st.Results) == 2 && st.Results[0].Error != "" && st.Results[1].Mapped.IsValid()
	})
}

func TestSTUNNotFromLoopbackToInternet(t *testing.T) {
	a := newNodeWith(t, "Alice", false, func(o *Options) {
		o.STUN = true
		o.STUNServers = []string{"192.0.2.1:3478"}
	})
	waitFor(t, "unavailable", 10*time.Second, func() bool {
		st := a.m.STUN()
		return st.State == STUNUnavailable && st.Error != "" && !st.Running
	})
}

// A server that never answers doesn't hold up the others' answers.
func TestSTUNAnswersCountAtOnce(t *testing.T) {
	live := newFakeSTUN(t, 0)
	dead := newFakeSTUN(t, 0)
	dead.Close()
	start := time.Now()
	a := newNodeWith(t, "Alice", false, withSTUN(dead, live))
	waitFor(t, "class from the live server", stunWait/2, func() bool {
		r := a.m.Reachability()
		return r.Class == ClassNAT && r.STUN.State == STUNOK && r.STUN.Running
	})
	if st := a.m.STUN(); len(st.Results) != 1 || st.Results[0].Server != live.Addr().String() {
		t.Fatalf("results %+v", st.Results)
	}
	waitFor(t, "round over", 2*stunWait, func() bool {
		st := a.m.STUN()
		return !st.Running && len(st.Results) == 2 && st.Results[0].Error != ""
	})
	t.Logf("round took %v", time.Since(start))
}

// The friend code is "searching" until STUN has answered or given up, and
// again after a network change.
func TestCodeReachFollowsSTUN(t *testing.T) {
	// Listening on loopback, which here is on our own network.
	local := func(servers ...*fakeSTUN) func(*Options) {
		return func(o *Options) {
			withSTUN(servers...)(o)
			o.isPublic = isPublicAddr
		}
	}
	reach := func(n *node, want CodeReach) func() bool {
		return func() bool { return n.m.CodeReach() == want }
	}

	s := newFakeSTUN(t, 0)
	s.Map = func(a netip.AddrPort) netip.AddrPort {
		return netip.AddrPortFrom(netip.MustParseAddr("5.5.5.5"), a.Port())
	}
	a := newNodeWith(t, "Alice", false, local(s))
	waitFor(t, "found", 10*time.Second, reach(a, CodeInternet))

	silent := newFakeSTUN(t, 0)
	silent.Close()
	b := newNodeWith(t, "Bob", false, local(silent))
	if got := b.m.CodeReach(); got != CodeSearching {
		t.Fatalf("at the start: %s", got)
	}
	waitFor(t, "given up", 3*stunWait, reach(b, CodeLocal))
	b.m.NetworkChanged("test")
	waitFor(t, "searching again", stunWait, reach(b, CodeSearching))
	waitFor(t, "given up again", 3*stunWait, reach(b, CodeLocal))
	b.m.SetAddresses([]string{"me.example.net:47530"})
	waitFor(t, "DNS name", 5*time.Second, reach(b, CodeInternet))
}
