// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/stun"
)

// DefaultSTUNServers are asked for our external address unless the user
// lists others: two providers, so one going away doesn't leave us blind and
// a symmetric NAT shows up as two different ports.
var DefaultSTUNServers = []string{"stun.l.google.com:19302", "stun.cloudflare.com:3478"}

const (
	stunEvery     = 12 * time.Minute
	stunFailRetry = 3 * time.Minute // when no server answered
	stunResend    = 1500 * time.Millisecond
	stunWait      = 4 * time.Second // per server, resend included
	stunResolve   = 5 * time.Second
)

// STUNState is where STUN queries stand.
type STUNState string

const (
	STUNOff         STUNState = "off"         // switched off
	STUNUnavailable STUNState = "unavailable" // no usable server, or not listening
	STUNPending     STUNState = "pending"     // not asked yet
	STUNOK          STUNState = "ok"          // at least one server answered
	STUNFailed      STUNState = "failed"      // no server answered
)

// STUNResult is one server's answer.
type STUNResult struct {
	Server string         // as configured, host:port
	Addr   netip.AddrPort // the address it was asked at
	Mapped netip.AddrPort // where it saw us (invalid on error)
	Error  string
}

// STUNStatus is the latest round of STUN queries.
type STUNStatus struct {
	State   STUNState
	Servers []string
	Results []STUNResult
	At      time.Time
	Error   string
	Running bool
}

type stunAnswer struct {
	from netip.AddrPort
	msg  []byte
}

// SetSTUN turns STUN queries on or off.
func (m *Manager) SetSTUN(on bool) {
	m.mu.Lock()
	m.stunOn = on
	if on {
		m.startSTUNLocked()
	}
	m.mu.Unlock()
	if !on {
		m.stopSTUN()
	}
	m.reachChanged()
}

// SetSTUNServers replaces the servers asked (nil: the defaults) and asks
// them again.
func (m *Manager) SetSTUNServers(servers []string) {
	m.mu.Lock()
	m.stunServers = slices.Clone(servers)
	if m.stunCancel != nil {
		m.stun.State, m.stun.Error, m.stun.Results = STUNPending, "", nil
		m.stun.Servers = m.stunServerListLocked()
		m.pokeSTUNLocked()
	}
	m.mu.Unlock()
	m.reachChanged()
}

// STUNServers returns the servers asked.
func (m *Manager) STUNServers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stunServerListLocked()
}

func (m *Manager) stunServerListLocked() []string {
	if m.stunServers == nil {
		return slices.Clone(DefaultSTUNServers)
	}
	return slices.Clone(m.stunServers)
}

func (m *Manager) pokeSTUNLocked() {
	select {
	case m.stunWake <- struct{}{}:
	default:
	}
}

// startSTUNLocked starts querying on the current socket.
func (m *Manager) startSTUNLocked() {
	if m.stunCancel != nil || !m.stunOn || m.tr == nil || m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.stunCtx, m.stunCancel = ctx, cancel
	m.stun = STUNStatus{State: STUNPending, Servers: m.stunServerListLocked()}
	tr, bind := m.tr, listenAddrPort(m.udp)
	m.wg.Add(2)
	go func() {
		defer m.wg.Done()
		m.stunReader(ctx, tr)
	}()
	go func() {
		defer m.wg.Done()
		m.stunLoop(ctx, tr, bind)
	}()
}

// stopSTUN stops querying and forgets the answers.
func (m *Manager) stopSTUN() {
	m.mu.Lock()
	if m.stunCancel != nil {
		m.stunCancel()
		m.stunCtx, m.stunCancel = nil, nil
	}
	m.stun = STUNStatus{State: STUNOff}
	if m.stunOn {
		m.stun.State = STUNUnavailable
	}
	m.mu.Unlock()
}

// STUN returns the latest round of STUN queries.
func (m *Manager) STUN() STUNStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stunStatusLocked()
}

func (m *Manager) stunStatusLocked() STUNStatus {
	st := m.stun
	st.Servers = slices.Clone(st.Servers)
	st.Results = slices.Clone(st.Results)
	if st.State == "" {
		st.State = STUNOff
		if m.stunOn {
			st.State = STUNUnavailable
		}
	}
	return st
}

// stunReader hands STUN answers arriving on the peer socket to whoever
// waits for them. QUIC passes on packets with the two top bits clear,
// which STUN messages always have.
func (m *Manager) stunReader(ctx context.Context, tr *quic.Transport) {
	buf := make([]byte, 1500)
	for {
		n, from, err := tr.ReadNonQUICPacket(ctx, buf)
		if err != nil {
			return
		}
		b := buf[:n]
		ua, ok := from.(*net.UDPAddr)
		if !ok || !stun.IsMessage(b) {
			continue
		}
		m.mu.Lock()
		ch := m.stunWaits[stun.Transaction(b)]
		m.mu.Unlock()
		if ch != nil {
			a := ua.AddrPort()
			select {
			case ch <- stunAnswer{from: netip.AddrPortFrom(a.Addr().Unmap(), a.Port()), msg: slices.Clone(b)}:
			default:
			}
		}
	}
}

func (m *Manager) stunLoop(ctx context.Context, tr *quic.Transport, bind netip.AddrPort) {
	for {
		ok := m.stunRound(ctx, tr, bind)
		next := stunEvery
		if !ok {
			next = stunFailRetry
		}
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-m.stunWake:
			t.Stop()
		}
	}
}

// stunRound asks every server at once. It reports whether any answered.
func (m *Manager) stunRound(ctx context.Context, tr *quic.Transport, bind netip.AddrPort) bool {
	m.mu.Lock()
	if m.stunCtx != ctx {
		m.mu.Unlock()
		return false
	}
	servers := m.stunServerListLocked()
	// Until a server answers again, its last answer stands (if the list
	// is the same).
	shown := make([]STUNResult, len(servers))
	done := make([]bool, len(servers))
	if slices.Equal(m.stun.Servers, servers) {
		for _, r := range m.stun.Results {
			if i := slices.Index(servers, r.Server); i >= 0 {
				shown[i], done[i] = r, true
			}
		}
	}
	m.stun.Running = true
	m.stun.Servers = servers
	m.mu.Unlock()
	m.emit(Event{Kind: ReachabilityChanged})

	// Each answer counts as soon as it arrives, so one server that doesn't
	// answer doesn't hold up the others.
	results := make([]STUNResult, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := m.stunQuery(ctx, tr, bind, s)
			m.mu.Lock()
			results[i] = res
			if m.stunCtx != ctx {
				m.mu.Unlock()
				return
			}
			shown[i], done[i] = res, true
			m.stun.Results = m.stun.Results[:0:0]
			for j, r := range shown {
				if done[j] {
					m.stun.Results = append(m.stun.Results, r)
				}
			}
			if res.Mapped.IsValid() && m.stun.State != STUNOK {
				m.stun.State, m.stun.Error = STUNOK, ""
			}
			m.mu.Unlock()
			m.reachChanged()
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return false
	}

	st := STUNStatus{State: STUNFailed, Servers: servers, Results: results, At: time.Now()}
	usable := 0
	var errs []string
	for _, r := range results {
		if r.Mapped.IsValid() {
			st.State = STUNOK
		}
		if r.Addr.IsValid() {
			usable++
		}
		if r.Error != "" {
			errs = append(errs, r.Server+": "+r.Error)
		}
	}
	switch {
	case len(servers) == 0:
		st.State, st.Error = STUNUnavailable, "no STUN servers are configured"
	case usable == 0 && st.State != STUNOK:
		st.State = STUNUnavailable
		st.Error = "no STUN server could be reached from " + bind.Addr().String()
		if len(errs) > 0 {
			st.Error = errs[0]
		}
	case st.State == STUNFailed:
		st.Error = "no STUN server answered"
	}
	m.log.Info("STUN", "state", st.State, "results", stunLog(results))
	m.mu.Lock()
	if m.stunCtx != ctx || ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	m.stun = st
	m.mu.Unlock()
	m.reachChanged()
	return st.State == STUNOK
}

func stunLog(rs []STUNResult) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		switch {
		case r.Mapped.IsValid():
			out[i] = r.Server + "=" + r.Mapped.String()
		default:
			out[i] = r.Server + ": " + r.Error
		}
	}
	return out
}

// stunQuery asks one server, once more if the first request gets no
// answer.
func (m *Manager) stunQuery(ctx context.Context, tr *quic.Transport, bind netip.AddrPort, server string) STUNResult {
	res := STUNResult{Server: server}
	addr, err := resolveSTUN(ctx, server, bind)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Addr = addr
	id, req := stun.NewRequest()
	ch := make(chan stunAnswer, 4)
	m.mu.Lock()
	m.stunWaits[id] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.stunWaits, id)
		m.mu.Unlock()
	}()

	ua := net.UDPAddrFromAddrPort(addr)
	if _, err := tr.WriteTo(req, ua); err != nil {
		res.Error = err.Error()
		return res
	}
	deadline := time.NewTimer(stunWait)
	defer deadline.Stop()
	resend := time.NewTimer(stunResend)
	defer resend.Stop()
	for {
		select {
		case <-ctx.Done():
			res.Error = "cancelled"
			return res
		case <-deadline.C:
			res.Error = "no answer"
			return res
		case <-resend.C:
			tr.WriteTo(req, ua)
		case a := <-ch:
			if a.from != addr {
				continue // someone else guessing our transaction ID
			}
			mapped, err := stun.ParseResponse(a.msg)
			if err != nil {
				res.Error = err.Error()
				return res
			}
			res.Mapped = netip.AddrPortFrom(mapped.Addr().Unmap(), mapped.Port())
			return res
		}
	}
}

var errLoopbackOnly = errors.New("not asked: Relvia listens on loopback only")

// resolveSTUN finds the address to ask a server at from our socket: one of
// the socket's family, and loopback only from a loopback socket (tests),
// never otherwise.
func resolveSTUN(ctx context.Context, server string, bind netip.AddrPort) (netip.AddrPort, error) {
	host, portStr, err := net.SplitHostPort(server)
	if err != nil {
		return netip.AddrPort{}, err
	}
	port, err := net.LookupPort("udp", portStr)
	if err != nil {
		return netip.AddrPort{}, err
	}
	var ips []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{a}
	} else if bind.Addr().IsLoopback() && host != "localhost" {
		// Not even a DNS query for a server we couldn't reach.
		return netip.AddrPort{}, errLoopbackOnly
	} else {
		rctx, cancel := context.WithTimeout(ctx, stunResolve)
		defer cancel()
		ips, err = net.DefaultResolver.LookupNetIP(rctx, "ip", host)
		if err != nil {
			var de *net.DNSError
			if errors.As(err, &de) && de.IsNotFound {
				return netip.AddrPort{}, errors.New("unknown host " + host)
			}
			return netip.AddrPort{}, err
		}
	}
	b := bind.Addr()
	loop := b.IsLoopback()
	want4 := b.Is4() || b.Is4In6()
	want6 := b.Is6() && !b.Is4In6() && !b.IsUnspecified()
	var pick netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if ip.IsLoopback() != loop || (want4 && !ip.Is4()) || (want6 && !ip.Is6()) {
			continue
		}
		// From a dual-stack socket, prefer IPv4: that's where NAT is.
		if !pick.IsValid() || (ip.Is4() && !pick.Is4()) {
			pick = ip
		}
	}
	if !pick.IsValid() {
		if loop {
			return netip.AddrPort{}, errLoopbackOnly
		}
		return netip.AddrPort{}, errors.New("no address of " + host + " is usable from " + b.String())
	}
	return netip.AddrPortFrom(pick, uint16(port)), nil
}
