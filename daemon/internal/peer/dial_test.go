// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPickDialAddrs: a dual-stack socket gets both IP versions in turn,
// starting with the resolver's choice; one bound to a single version gets
// only that one.
func TestPickDialAddrs(t *testing.T) {
	for _, c := range []struct {
		local, ips, want string
	}{
		{"::", "2001:db8::1 192.0.2.1", "2001:db8::1 192.0.2.1"},
		{"::", "192.0.2.1 2001:db8::1", "192.0.2.1 2001:db8::1"},
		{"", "2001:db8::1 192.0.2.1", "2001:db8::1 192.0.2.1"},
		// Many IPv6 addresses don't push out the IPv4 one.
		{"::", "2001:db8::1 2001:db8::2 2001:db8::3 2001:db8::4 2001:db8::5 192.0.2.1",
			"2001:db8::1 192.0.2.1 2001:db8::2 2001:db8::3"},
		{"::", "192.0.2.1 ::ffff:192.0.2.1 192.0.2.1", "192.0.2.1"},
		{"127.0.0.1", "2001:db8::1 192.0.2.1 192.0.2.2", "192.0.2.1 192.0.2.2"},
		{"0.0.0.0", "2001:db8::1 192.0.2.1", "192.0.2.1"},
		{"::ffff:127.0.0.1", "2001:db8::1 ::ffff:192.0.2.2", "192.0.2.2"},
		{"::1", "192.0.2.1 2001:db8::1", "2001:db8::1"},
		{"127.0.0.1", "2001:db8::1", ""},
	} {
		var local netip.Addr
		if c.local != "" {
			local = netip.MustParseAddr(c.local)
		}
		if got, want := pickDialAddrs(addrList(c.ips), local), addrList(c.want); !slices.Equal(got, want) {
			t.Errorf("local %q, %s: got %v, want %v", c.local, c.ips, got, want)
		}
	}
}

func addrList(s string) []netip.Addr {
	var out []netip.Addr
	for _, f := range strings.Fields(s) {
		out = append(out, netip.MustParseAddr(f))
	}
	return out
}

// dialRecorder counts the addresses a node dials.
type dialRecorder struct {
	mu    sync.Mutex
	count map[netip.AddrPort]int
}

func (r *dialRecorder) record(ap netip.AddrPort) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.count == nil {
		r.count = map[netip.AddrPort]int{}
	}
	r.count[ap]++
}

// TestDialNameSecondAddress: a friend whose DNS name lists an address that
// doesn't work first is reached at the next one.
func TestDialNameSecondAddress(t *testing.T) {
	a := newNodeWith(t, "Alice", false, func(o *Options) {
		o.lookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "bob.example" {
				return nil, errors.New("unexpected lookup of " + host)
			}
			return addrList("127.0.0.2 127.0.0.1"), nil
		}
	})
	b := newNode(t, "Bob", false)
	b.addNoAddr(a)
	_, port, err := net.SplitHostPort(b.m.ListenAddress())
	if err != nil {
		t.Fatal(err)
	}
	a.addNoAddr(b)
	a.m.mu.Lock()
	f := a.m.friends[b.id.ID]
	a.m.mu.Unlock()
	if err := a.m.dialAddrs(context.Background(), f, []string{"bob.example:" + port}, "direct", ""); err != nil {
		t.Fatal(err)
	}
	connected(t, a, b)
}

// TestDialNameTargets: an address that is also listed as an IP is dialed
// once, a slow DNS server doesn't hold up the IP addresses, and errors say
// which of a name's addresses they are about.
func TestDialNameTargets(t *testing.T) {
	var rec dialRecorder
	ipDialed := make(chan struct{})
	var once sync.Once
	a := newNodeWith(t, "Alice", false, func(o *Options) {
		o.canDial = func(ap netip.AddrPort) bool {
			rec.record(ap)
			once.Do(func() { close(ipDialed) })
			return false
		}
		o.lookupIP = func(ctx context.Context, _ string) ([]netip.Addr, error) {
			select {
			case <-ipDialed:
				return addrList("192.0.2.1 192.0.2.2"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	})
	b := newNode(t, "Bob", false)
	a.addNoAddr(b)
	a.m.mu.Lock()
	f := a.m.friends[b.id.ID]
	a.m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := a.m.dialAddrs(ctx, f, []string{"bob.example:47530", "192.0.2.1:47530"}, "direct", "")
	if err == nil || !strings.Contains(err.Error(), "bob.example:47530 (192.0.2.2): ") {
		t.Errorf("error %v", err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, s := range []string{"192.0.2.1:47530", "192.0.2.2:47530"} {
		if n := rec.count[netip.MustParseAddrPort(s)]; n != 1 {
			t.Errorf("%s dialed %d times, want once", s, n)
		}
	}
}
