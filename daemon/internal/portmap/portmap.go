// SPDX-License-Identifier: GPL-3.0-or-later

// Package portmap asks the home router to forward the peer port: UPnP-IGD,
// PCP and NAT-PMP are tried together, the first mapping that works (in
// that order of preference) is kept and renewed, and the router's view of
// its external address is reported for reachability diagnostics.
package portmap

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"net/url"
	"sync"
	"time"
)

// Protocol names how a mapping was made.
type Protocol string

const (
	UPnP   Protocol = "upnp"
	PCP    Protocol = "pcp"
	NATPMP Protocol = "natpmp"
)

// State is where mapping stands.
type State string

const (
	StateOff         State = "off"         // not enabled
	StateProbing     State = "probing"     // looking for a router
	StateMapped      State = "mapped"      // the port is forwarded
	StateUnavailable State = "unavailable" // no router answered
	StateFailed      State = "failed"      // a router answered but refused
)

// Status is the current mapping.
type Status struct {
	State    State
	Protocol Protocol
	// External is the mapped address (the IP may be unknown).
	External netip.AddrPort
	// RouterExternalIP is the address the router says it has on the
	// internet side. If that isn't public, the router is itself behind
	// another NAT (CGNAT or a second router).
	RouterExternalIP netip.Addr
	Gateway          netip.Addr
	Error            string
	Expires          time.Time // zero: permanent or none
	CheckedAt        time.Time
}

// Options configure a Mapper.
type Options struct {
	Log *slog.Logger
	// Port is the local UDP port to forward.
	Port uint16
	// OnChange is called when the status changes, from the mapper's own
	// goroutine (never from Start).
	OnChange func(Status)

	// For tests: the router's address, its NAT-PMP/PCP port, and a UPnP
	// device URL used instead of SSDP discovery. NoUPnP and NoPMP turn a
	// method off.
	Gateway func() (netip.Addr, error)
	PMPPort int
	UPnPURL *url.URL
	NoUPnP  bool
	NoPMP   bool
}

const (
	pmpLifetime   = 2 * time.Hour
	probeTimeout  = 8 * time.Second
	retryFailed   = 5 * time.Minute
	recheckStatic = 15 * time.Minute
	minRenew      = 30 * time.Second
	deleteTimeout = 2 * time.Second
)

// mapping is what we hold on the router.
type mapping struct {
	proto    Protocol
	gateway  netip.Addr
	external netip.AddrPort
	routerIP netip.Addr
	lifetime time.Duration // 0: permanent
	igd      igd           // UPnP
	pmp      *pmpClient    // PCP / NAT-PMP
	nonce    [12]byte      // PCP
}

// Mapper keeps one port mapped while running.
type Mapper struct {
	opts    Options
	log     *slog.Logger
	refresh chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}

	mu     sync.Mutex
	status Status
	cur    *mapping
}

// New creates a mapper; Start begins mapping.
func New(opts Options) *Mapper {
	if opts.Gateway == nil {
		opts.Gateway = defaultGateway
	}
	if opts.PMPPort == 0 {
		opts.PMPPort = pmpPort
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	return &Mapper{opts: opts, log: opts.Log, refresh: make(chan struct{}, 1),
		status: Status{State: StateOff}}
}

// Start maps the port in the background and keeps it mapped.
func (m *Mapper) Start(ctx context.Context) {
	ctx, m.cancel = context.WithCancel(ctx)
	m.done = make(chan struct{})
	// Not setStatus: OnChange is never called from Start, so callers may
	// start a mapper while holding a lock that OnChange takes.
	m.mu.Lock()
	m.status = Status{State: StateProbing}
	m.mu.Unlock()
	go m.run(ctx)
}

// Stop removes the mapping (best effort) and stops.
func (m *Mapper) Stop() {
	if m.cancel == nil {
		return
	}
	m.cancel()
	<-m.done
	m.cancel = nil
}

// Refresh redoes the mapping soon, e.g. after a network change.
func (m *Mapper) Refresh() {
	select {
	case m.refresh <- struct{}{}:
	default:
	}
}

// Status returns the current state.
func (m *Mapper) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *Mapper) setStatus(st Status) {
	m.mu.Lock()
	old := m.status
	m.status = st
	m.mu.Unlock()
	if old.State != st.State || old.External != st.External || old.Error != st.Error ||
		old.RouterExternalIP != st.RouterExternalIP || old.Protocol != st.Protocol {
		if m.opts.OnChange != nil {
			m.opts.OnChange(st)
		}
	}
}

func (m *Mapper) run(ctx context.Context) {
	defer close(m.done)
	for {
		next := m.attempt(ctx)
		t := time.NewTimer(next)
		select {
		case <-t.C:
		case <-m.refresh:
			t.Stop()
			// The network changed: the old mapping may be on a router we
			// can no longer reach, so start afresh.
			m.release()
		case <-ctx.Done():
			t.Stop()
			m.release()
			m.setStatus(Status{State: StateOff})
			return
		}
	}
}

// attempt renews the current mapping or finds a new one, and says when to
// look again.
func (m *Mapper) attempt(ctx context.Context) time.Duration {
	m.mu.Lock()
	cur := m.cur
	m.mu.Unlock()
	if cur != nil {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		renewed, err := m.renew(pctx, cur)
		cancel()
		if err == nil {
			m.mapped(renewed)
			return renewAfter(renewed)
		}
		if ctx.Err() != nil {
			return time.Hour
		}
		m.log.Info("port mapping renewal failed; probing again", "protocol", cur.proto, "err", err)
		m.mu.Lock()
		m.cur = nil
		m.mu.Unlock()
	}

	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	got, st := m.probe(pctx)
	cancel()
	if ctx.Err() != nil {
		return time.Hour
	}
	if got != nil {
		m.log.Info("port mapped", "protocol", got.proto, "external", got.external,
			"router", got.gateway, "lifetime", got.lifetime)
		m.mapped(got)
		return renewAfter(got)
	}
	st.CheckedAt = time.Now()
	m.log.Info("no port mapping", "state", st.State, "err", st.Error)
	m.setStatus(st)
	return retryFailed
}

func renewAfter(mp *mapping) time.Duration {
	if mp.lifetime == 0 {
		return recheckStatic
	}
	return max(mp.lifetime/2, minRenew)
}

func (m *Mapper) mapped(mp *mapping) {
	m.mu.Lock()
	m.cur = mp
	m.mu.Unlock()
	st := Status{State: StateMapped, Protocol: mp.proto, External: mp.external,
		RouterExternalIP: mp.routerIP, Gateway: mp.gateway, CheckedAt: time.Now()}
	if mp.lifetime > 0 {
		st.Expires = time.Now().Add(mp.lifetime)
	}
	if !st.External.Addr().IsValid() && mp.routerIP.IsValid() {
		st.External = netip.AddrPortFrom(mp.routerIP, mp.external.Port())
	}
	m.setStatus(st)
}

// probe tries every method at once and keeps the preferred success.
func (m *Mapper) probe(ctx context.Context) (*mapping, Status) {
	type result struct {
		mp       *mapping
		routerIP netip.Addr
		gateway  netip.Addr
		err      error
		answered bool // a router responded, even if it refused
	}
	var upnpRes, pmpRes result
	var wg sync.WaitGroup
	if !m.opts.NoUPnP {
		wg.Add(1)
		go func() {
			defer wg.Done()
			upnpRes.mp, upnpRes.routerIP, upnpRes.gateway, upnpRes.answered, upnpRes.err = m.probeUPnP(ctx)
		}()
	}
	if !m.opts.NoPMP {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pmpRes.mp, pmpRes.routerIP, pmpRes.gateway, pmpRes.answered, pmpRes.err = m.probePMP(ctx)
		}()
	}
	wg.Wait()

	var chosen *mapping
	for _, r := range []result{upnpRes, pmpRes} {
		if r.mp == nil {
			continue
		}
		if chosen == nil {
			chosen = r.mp
			continue
		}
		// Keep one mapping only.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
		m.delete(dctx, r.mp)
		cancel()
	}
	if chosen != nil {
		return chosen, Status{}
	}
	st := Status{State: StateUnavailable}
	for _, r := range []result{upnpRes, pmpRes} {
		if r.routerIP.IsValid() && !st.RouterExternalIP.IsValid() {
			st.RouterExternalIP = r.routerIP
		}
		if r.gateway.IsValid() && !st.Gateway.IsValid() {
			st.Gateway = r.gateway
		}
		if r.answered {
			st.State = StateFailed
			if st.Error == "" && r.err != nil {
				st.Error = r.err.Error()
			}
		}
	}
	if st.State == StateUnavailable {
		st.Error = "no router answered UPnP, PCP or NAT-PMP"
	}
	return nil, st
}

func (m *Mapper) probeUPnP(ctx context.Context) (mp *mapping, routerIP, gw netip.Addr, answered bool, err error) {
	devs := discoverIGDs(ctx, m.opts.UPnPURL)
	if len(devs) == 0 {
		return nil, routerIP, gw, false, errors.New("UPnP: no router found")
	}
	for _, d := range devs {
		ip := upnpExternalIP(ctx, d)
		if ip.IsValid() && !routerIP.IsValid() {
			routerIP = ip
		}
		if !gw.IsValid() {
			gw = igdGateway(d)
		}
		ext, lease, e := upnpMap(ctx, d, m.opts.Port, m.wantExternal(UPnP))
		if e != nil {
			err = e
			continue
		}
		return &mapping{proto: UPnP, gateway: igdGateway(d), igd: d, lifetime: lease, routerIP: ip,
			external: netip.AddrPortFrom(ip, ext)}, ip, gw, true, nil
	}
	return nil, routerIP, gw, true, err
}

func (m *Mapper) probePMP(ctx context.Context) (mp *mapping, routerIP, gw netip.Addr, answered bool, err error) {
	gw, err = m.opts.Gateway()
	if err != nil {
		return nil, routerIP, gw, false, err
	}
	c := newPMPClient(gw, m.opts.PMPPort)
	nonce := newNonce()
	r, err := c.pcpMap(ctx, nonce, m.opts.Port, netip.AddrPortFrom(netip.Addr{}, m.wantExternal(PCP)), pmpLifetime)
	if err == nil {
		return &mapping{proto: PCP, gateway: gw, pmp: c, nonce: nonce, external: r.external,
			routerIP: r.external.Addr(), lifetime: r.lifetime}, r.external.Addr(), gw, true, nil
	}
	if !errors.Is(err, errUnsupportedVersion) {
		if errors.Is(err, errNoAnswer) {
			return nil, routerIP, gw, false, err
		}
		return nil, routerIP, gw, true, err
	}
	// NAT-PMP.
	routerIP, _ = c.pmpExternalIP(ctx)
	r, err = c.pmpMap(ctx, m.opts.Port, m.wantExternal(NATPMP), pmpLifetime)
	if err != nil {
		return nil, routerIP, gw, true, err
	}
	return &mapping{proto: NATPMP, gateway: gw, pmp: c, lifetime: r.lifetime, routerIP: routerIP,
		external: netip.AddrPortFrom(routerIP, r.external.Port())}, routerIP, gw, true, nil
}

// wantExternal suggests the external port: the one we had, else the same
// as the internal port.
func (m *Mapper) wantExternal(p Protocol) uint16 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.status; st.Protocol == p && st.External.Port() != 0 {
		return st.External.Port()
	}
	return m.opts.Port
}

func (m *Mapper) renew(ctx context.Context, cur *mapping) (*mapping, error) {
	next := *cur
	switch cur.proto {
	case UPnP:
		ext, lease, err := upnpMap(ctx, cur.igd, m.opts.Port, cur.external.Port())
		if err != nil {
			return nil, err
		}
		next.lifetime = lease
		if ip := upnpExternalIP(ctx, cur.igd); ip.IsValid() {
			next.routerIP = ip
		}
		next.external = netip.AddrPortFrom(next.routerIP, ext)
	case PCP:
		r, err := cur.pmp.pcpMap(ctx, cur.nonce, m.opts.Port, cur.external, pmpLifetime)
		if err != nil {
			return nil, err
		}
		next.external, next.routerIP, next.lifetime = r.external, r.external.Addr(), r.lifetime
	case NATPMP:
		r, err := cur.pmp.pmpMap(ctx, m.opts.Port, cur.external.Port(), pmpLifetime)
		if err != nil {
			return nil, err
		}
		if ip, err := cur.pmp.pmpExternalIP(ctx); err == nil {
			next.routerIP = ip
		}
		next.external = netip.AddrPortFrom(next.routerIP, r.external.Port())
		next.lifetime = r.lifetime
	}
	return &next, nil
}

// release deletes the current mapping, if any.
func (m *Mapper) release() {
	m.mu.Lock()
	cur := m.cur
	m.cur = nil
	m.mu.Unlock()
	if cur == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	m.delete(ctx, cur)
}

func (m *Mapper) delete(ctx context.Context, mp *mapping) {
	var err error
	switch mp.proto {
	case UPnP:
		err = upnpDelete(ctx, mp.igd, mp.external.Port())
	case PCP:
		_, err = mp.pmp.pcpMap(ctx, mp.nonce, m.opts.Port, mp.external, 0)
	case NATPMP:
		_, err = mp.pmp.pmpMap(ctx, m.opts.Port, 0, 0)
	}
	if err != nil {
		m.log.Debug("removing port mapping", "protocol", mp.proto, "err", err)
	}
}
