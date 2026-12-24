// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/portmap"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Hello features for this file's and intro.go's messages.
const (
	FeatureReach = "reach/1"
	FeatureIntro = "intro/1"
)

const (
	reachDebounce = 300 * time.Millisecond
	// How often to re-test the port, and how soon to retry a test nobody
	// answered.
	dialBackEvery = 30 * time.Minute
	dialBackRetry = 2 * time.Minute
	dialBackWait  = 20 * time.Second
	dialBackDial  = 8 * time.Second
	// A friend may ask us to dial back this often, to at most this many
	// addresses.
	dialBackMinInterval = 10 * time.Second
	maxDialBackAddrs    = 4
	// dialBackAskInterval is how often we ask the same friend: they ignore
	// requests that come sooner than dialBackMinInterval.
	dialBackAskInterval = dialBackMinInterval + time.Second
)

// portTest is the port test over one IP version.
type portTest struct {
	DialBack
	// wanted: test again even if none is due.
	wanted bool
	// waiting: a test is due and a friend can do it, but not just yet.
	waiting bool
}

// netState is what a port test depends on. If it changed while the test
// ran, the result may be about a port that was closed, or a network we've
// left, and says nothing.
type netState struct {
	network uint64
	mapper  *portmap.Mapper // IPv4 only: routers map no IPv6 ports for us
	mapping uint64
}

func (m *Manager) netStateLocked(v4 bool) netState {
	s := netState{network: m.netChanges}
	if v4 && m.mapper != nil {
		s.mapper, s.mapping = m.mapper, m.mapper.Changes()
	}
	return s
}

// resetPortTestsLocked forgets the port tests, which were about another
// network or port.
func (m *Manager) resetPortTestsLocked() {
	m.netChanges++
	m.dialBack = portTest{DialBack: DialBack{State: PortUnknown}}
	m.dialBack6 = portTest{DialBack: DialBack{State: PortUnknown}}
}

type probeWait struct {
	peer identity.PeerID
	ch   chan dialBackOutcome
}

type dialBackOutcome struct {
	ok      bool
	err     string
	arrived bool // our side saw the probe
}

func randUint64() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return binary.LittleEndian.Uint64(b[:])
}

// --- Settings ------------------------------------------------------------

// SetAddresses replaces the manual addresses put first in our friend code.
func (m *Manager) SetAddresses(addrs []string) {
	m.mu.Lock()
	m.manual = slices.Clone(addrs)
	m.mu.Unlock()
	m.reachChanged()
}

// ManualAddresses returns the manual addresses.
func (m *Manager) ManualAddresses() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.manual)
}

// SetPortMapping turns automatic port mapping on or off.
func (m *Manager) SetPortMapping(on bool) {
	m.mu.Lock()
	m.portMapping = on
	if on {
		m.startMapperLocked()
	}
	m.mu.Unlock()
	if !on {
		m.stopMapper()
	}
	m.reachChanged()
}

// SetLANDiscovery turns LAN discovery on or off.
func (m *Manager) SetLANDiscovery(on bool) {
	m.mu.Lock()
	m.lanDiscovery = on
	if on {
		m.startLANLocked()
	}
	m.mu.Unlock()
	if !on {
		m.stopLAN()
	}
	m.reachChanged()
}

// SetIntroductions allows or refuses introductions, both ways.
func (m *Manager) SetIntroductions(on bool) {
	m.mu.Lock()
	m.introductions = on
	m.mu.Unlock()
	m.reachChanged()
}

// Reachability returns our current diagnosis.
func (m *Manager) Reachability() Reachability {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.reach
	r.Observations = slices.Clone(r.Observations)
	r.External = slices.Clone(r.External)
	r.Suggestions = slices.Clone(r.Suggestions)
	r.DialBack = m.dialBack.DialBack
	if r.IPv6 {
		r.DialBack = m.dialBack6.DialBack
	}
	r.DialBack.Running = m.dialBack.Running || m.dialBack.waiting || m.dialBack6.Running || m.dialBack6.waiting
	r.Mapping = m.mapping
	r.STUN = m.stunStatusLocked()
	r.PortMapping, r.LANDiscovery, r.Introductions = m.portMapping, m.lanDiscovery, m.introductions
	r.Relay = m.relayStatusLocked()
	return r
}

// CheckReachability re-tests the port (if a friend can help), once the
// router has confirmed the port mapping.
func (m *Manager) CheckReachability() {
	m.mu.Lock()
	m.dialBack.wanted, m.dialBack6.wanted = true, true
	if m.mapper != nil {
		m.mapper.Refresh()
	}
	m.mu.Unlock()
	m.maybeDialBack()
}

// --- Port mapping ----------------------------------------------------------

func (m *Manager) startMapperLocked() {
	if m.mapper != nil || !m.portMapping || m.udp == nil || m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	ap := listenAddrPort(m.udp)
	if ap.Addr().IsLoopback() {
		return
	}
	opts := m.opts.PortMap
	opts.Log = m.log.With("component", "portmap")
	opts.Port = ap.Port()
	opts.OnChange = m.mappingChanged
	opts.OnSettled = m.reachChanged // a port test may be waiting for it
	m.mapper = portmap.New(opts)
	m.mapper.Start(m.ctx)
	m.mapping = m.mapper.Status()
}

func (m *Manager) stopMapper() {
	m.mu.Lock()
	mp := m.mapper
	m.mapper = nil
	m.mu.Unlock()
	if mp != nil {
		mp.Stop()
	}
	m.mu.Lock()
	m.setMappingLocked(portmap.Status{State: portmap.StateOff})
	m.mu.Unlock()
}

func (m *Manager) mappingChanged(st portmap.Status) {
	m.mu.Lock()
	if m.mapper == nil && st.State != portmap.StateOff {
		m.mu.Unlock()
		return
	}
	m.setMappingLocked(st)
	m.mu.Unlock()
	m.reachChanged()
}

// setMappingLocked records the mapping. If it opened or closed the port,
// the last test over IPv4 no longer holds.
func (m *Manager) setMappingLocked(st portmap.Status) {
	old := m.mapping
	m.mapping = st
	was, is := old.State == portmap.StateMapped, st.State == portmap.StateMapped
	if was != is || (is && old.External != st.External) {
		m.dialBack.State, m.dialBack.Error, m.dialBack.wanted = PortUnknown, "", true
	}
}

// --- Diagnosis -------------------------------------------------------------

// reachChanged recomputes reachability shortly (changes come in bursts).
func (m *Manager) reachChanged() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	m.reachStale = true
	if m.reachTimer == nil {
		m.reachTimer = time.AfterFunc(reachDebounce, m.updateReach)
	} else {
		m.reachTimer.Reset(reachDebounce)
	}
}

func (m *Manager) updateReach() {
	local := m.localAddrs()
	localSet := map[netip.Addr]bool{}
	var lanAddr string
	for _, a := range local {
		localSet[a.ip] = true
		if lanAddr == "" && !a.virtual && a.ip.Is4() && a.ip.IsPrivate() {
			lanAddr = a.ip.String()
		}
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	m.reachStale = false
	in := classInput{local: localSet, mapping: m.mapping, dialBack: m.dialBack.DialBack, dialBack6: m.dialBack6.DialBack}
	if m.udp != nil {
		in.listenPort = listenAddrPort(m.udp).Port()
	}
	for id, f := range m.friends {
		if s := f.sess; s != nil && s.observed.IsValid() {
			name := f.rec.Nickname
			if name == "" {
				name = f.rec.Name
			}
			in.obs = append(in.obs, Observation{Friend: id, Name: name, Addr: s.observed, Outside: m.isPublic(s.observed.Addr())})
		}
	}
	slices.SortFunc(in.obs, func(a, b Observation) int { return a.Friend.Compare(b.Friend) })
	stunSt := m.stunStatusLocked()
	for _, res := range stunSt.Results {
		if res.Mapped.IsValid() {
			in.obs = append(in.obs, Observation{Server: res.Server, Name: res.Server, Addr: res.Mapped,
				Outside: m.isPublic(res.Mapped.Addr())})
		}
	}
	r := classify(in)
	r.STUN = stunSt
	r.PortMapping, r.LANDiscovery, r.Introductions = m.portMapping, m.lanDiscovery, m.introductions
	manual := slices.Clone(m.manual)
	udp := m.udp
	searching := stunSt.State == STUNPending || (m.mapper != nil && m.mapper.Busy())
	m.mu.Unlock()

	r.explain(lanAddr)
	var addrs []string
	if udp != nil {
		addrs = advertisedAddresses(listenAddrPort(udp), manual, r.External, local)
	} else {
		addrs = manual
	}

	m.mu.Lock()
	classChanged := r.Class != m.reach.Class || r.Port != m.reach.Port
	addrsChanged := !slices.Equal(addrs, m.advertised)
	if classChanged {
		m.log.Info("reachability", "class", r.Class, "port", r.Port, "external", r.External)
	}
	m.reach, m.advertised = r, addrs
	m.codeReach = codeReach(addrs, m.isPublic, searching)
	sessions := m.sessionsLocked()
	m.mu.Unlock()

	if classChanged {
		m.sendReach(sessions)
	}
	if addrsChanged {
		m.broadcastProfile(sessions)
	}
	m.emit(Event{Kind: ReachabilityChanged})
	m.maybeDialBack()
}

func (m *Manager) reachMessage() *pb.Envelope {
	m.mu.Lock()
	r, relays := m.reach, m.relayOn
	m.mu.Unlock()
	return &pb.Envelope{Msg: &pb.Envelope_Reachability{Reachability: &pb.Reachability{
		Class: classProto[r.Class], Port: portProto[r.Port], Relays: relays,
	}}}
}

// sendReach tells friends our reachability.
func (m *Manager) sendReach(sessions []*session) {
	env := m.reachMessage()
	for _, s := range sessions {
		if s.has(FeatureReach) {
			go s.send(env)
		}
	}
}

// broadcastReach tells every connected friend our reachability.
func (m *Manager) broadcastReach() {
	m.mu.Lock()
	sessions := m.sessionsLocked()
	m.mu.Unlock()
	m.sendReach(sessions)
}

// sessionReach runs when a friend connects: tell them our reachability
// and account for where they see us.
func (m *Manager) sessionReach(s *session) {
	if s.has(FeatureReach) {
		go s.send(m.reachMessage())
	}
	if s.has(FeatureIntro) {
		// A friend who can introduce us came online: retry the friends we
		// couldn't reach now rather than at the next introduction slot.
		m.mu.Lock()
		if m.introductions {
			for id, f := range m.friends {
				if id != s.peer && f.sess == nil && f.lastErr != "" && !f.requestSent {
					f.introAt = time.Time{}
					select {
					case f.wake <- struct{}{}:
					default:
					}
				}
			}
		}
		m.mu.Unlock()
	}
	m.reachChanged()
}

// reachReceived records a friend's reachability.
func (m *Manager) reachReceived(s *session, msg *pb.Reachability) {
	if msg.Relays != s.relays.Swap(msg.Relays) && msg.Relays && !s.relayed() {
		m.relayHelperOnline(s)
	}
	class, port := int(msg.Class), int(msg.Port)
	m.mu.Lock()
	f, ok := m.friends[s.peer]
	if !ok || f.sess != s || (f.rec.ReachClass == class && f.rec.ReachPort == port) {
		m.mu.Unlock()
		return
	}
	f.rec.ReachClass, f.rec.ReachPort = class, port
	m.mu.Unlock()
	_ = m.opts.Store.SetFriendReach(m.ctx, s.peer, class, port)
	m.emit(Event{Kind: FriendChanged, ID: s.peer})
}

// --- Dial-back ---------------------------------------------------------------

// maybeDialBack asks friends outside our network to test our port, over
// IPv4 and IPv6 separately, when a test is due (or wanted) and one can help.
// Every change of what it depends on comes by here again (reachChanged).
func (m *Manager) maybeDialBack() {
	m.maybeDialBackOver(&m.dialBack, true)
	m.maybeDialBackOver(&m.dialBack6, false)
}

// dialBackTarget is the best external address of an IP version.
func dialBackTarget(external []string, v4 bool) (netip.AddrPort, bool) {
	for _, s := range external {
		if ap, err := netip.ParseAddrPort(s); err == nil && isIPv4(ap.Addr()) == v4 {
			return ap, true
		}
	}
	return netip.AddrPort{}, false
}

// maybeDialBackOver is maybeDialBack for one IP version, whose test is
// *test (guarded by m.mu).
func (m *Manager) maybeDialBackOver(test *portTest, v4 bool) {
	m.mu.Lock()
	if m.reachStale || test.Running || m.ctx == nil || m.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	wasWaiting := test.waiting
	test.waiting = false
	notNow := func() {
		changed := test.waiting != wasWaiting
		m.mu.Unlock()
		if changed {
			m.emit(Event{Kind: ReachabilityChanged})
		}
	}
	targetAP, ok := dialBackTarget(m.reach.External, v4)
	if !ok {
		notNow()
		return
	}
	target := targetAP.String()
	db := *test
	due := db.wanted || target != db.Address || time.Since(db.At) > dialBackEvery ||
		(db.State == PortUnknown && time.Since(db.At) > dialBackRetry)
	if !due {
		notNow()
		return
	}
	// A helper must see us from outside, or it would test the LAN path, and
	// at the target's IP: it dials no other (see dialBackTargets), so a
	// friend connected over IPv6 can't test our IPv4 address. Prefer a
	// different friend from last time.
	var helpers []*session
	for _, f := range m.friends {
		if s := f.sess; s != nil && s.has(FeatureReach) && s.observed.Addr() == targetAP.Addr() && m.isPublic(s.observed.Addr()) {
			helpers = append(helpers, s)
		}
	}
	if len(helpers) == 0 {
		notNow()
		return
	}
	// Not while the router is being asked for the port: it may be closed
	// for a moment. OnSettled brings us back here.
	wait := v4 && m.mapper != nil && m.mapper.Busy()
	if !wait {
		ready := slices.DeleteFunc(slices.Clone(helpers), func(s *session) bool {
			return time.Since(s.askedDialBack) < dialBackAskInterval
		})
		if len(ready) == 0 {
			wait = true
			first := slices.MinFunc(helpers, func(a, b *session) int { return a.askedDialBack.Compare(b.askedDialBack) })
			time.AfterFunc(time.Until(first.askedDialBack.Add(dialBackAskInterval)), m.reachChanged)
		}
		helpers = ready
	}
	if wait {
		test.waiting = true
		notNow()
		return
	}
	slices.SortFunc(helpers, func(a, b *session) int {
		return boolCmp(a.peer == db.Friend, b.peer == db.Friend)
	})
	helper := helpers[0]
	mapped := m.mapping.State == portmap.StateMapped && target == m.mapping.External.String()
	helper.askedDialBack = time.Now()
	test.Running, test.wanted = true, false
	before := m.netStateLocked(v4)
	m.mu.Unlock()
	m.emit(Event{Kind: ReachabilityChanged})
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if res, ok := m.runDialBack(helper, target, mapped); ok {
			m.dialBackDone(test, v4, before, res)
		} else {
			m.dialBackLost(test, before)
		}
	}()
}

// dialBackDone records a port test's result, unless what it depends on (see
// netState) changed since before: then it's tested again.
func (m *Manager) dialBackDone(test *portTest, v4 bool, before netState, res DialBack) {
	m.mu.Lock()
	now := m.netStateLocked(v4)
	switch {
	case now.network != before.network:
		// The test was reset, and another may be running already.
	case now != before:
		m.log.Debug("port test ignored: the port mapping changed meanwhile", "result", res.State)
		test.DialBack = DialBack{State: PortUnknown, Address: res.Address, Friend: res.Friend}
		test.wanted = true
	default:
		test.DialBack = res
	}
	m.mu.Unlock()
	m.reachChanged()
}

// dialBackLost: a port test ended without a result. The last result stands,
// and it's tested again once a friend can help.
func (m *Manager) dialBackLost(test *portTest, before netState) {
	m.mu.Lock()
	if m.netChanges == before.network { // else the test was reset
		test.Running, test.wanted = false, true
	}
	m.mu.Unlock()
	m.reachChanged()
}

// runDialBack asks helper to test target. It returns false if the
// connection to helper ended before the answer, or we stopped.
func (m *Manager) runDialBack(helper *session, target string, mapped bool) (DialBack, bool) {
	nonce := randUint64()
	ch := make(chan dialBackOutcome, 4)
	m.mu.Lock()
	m.probes[nonce] = &probeWait{peer: helper.peer, ch: ch}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.probes, nonce)
		m.mu.Unlock()
	}()

	res := DialBack{State: PortUnknown, Address: target, Friend: helper.peer}
	addr, err := identity.ParseAddress(target)
	if err == nil {
		err = helper.send(&pb.Envelope{Msg: &pb.Envelope_DialBackRequest{DialBackRequest: &pb.DialBackRequest{
			Nonce: nonce, Addresses: []*pb.Address{addr},
		}}})
	}
	if err != nil {
		m.log.Debug("port test not sent", "by", helper.peer.Fingerprint(), "err", err)
		return DialBack{}, false
	}
	answered := func(o dialBackOutcome) {
		switch {
		case o.ok || o.arrived:
			res.State = PortOpen
			if mapped {
				res.State = PortMapped
			}
		default:
			res.State, res.Error = PortClosed, o.err
		}
	}
	t := time.NewTimer(dialBackWait)
	defer t.Stop()
	select {
	case o := <-ch:
		answered(o)
	case <-helper.done:
		// Most often because both of us dialed and the other connection was
		// kept. The answer may have come just before.
		select {
		case o := <-ch:
			answered(o)
		default:
			m.log.Debug("port test lost with the connection", "by", helper.peer.Fingerprint())
			return DialBack{}, false
		}
	case <-t.C:
		res.Error = "the friend asked didn't answer"
	case <-m.ctx.Done():
		return DialBack{}, false
	}
	res.At = time.Now()
	m.log.Info("port test", "address", target, "by", helper.peer.Fingerprint(), "result", res.State, "err", res.Error)
	return res, true
}

// probeArrived: a dial-back connection from a friend reached us.
func (m *Manager) probeArrived(from identity.PeerID, nonce uint64) {
	m.mu.Lock()
	pw := m.probes[nonce]
	m.mu.Unlock()
	if pw != nil && pw.peer == from {
		select {
		case pw.ch <- dialBackOutcome{arrived: true}:
		default:
		}
	}
}

func (m *Manager) dialBackReported(s *session, res *pb.DialBackResult) {
	m.mu.Lock()
	pw := m.probes[res.Nonce]
	m.mu.Unlock()
	if pw != nil && pw.peer == s.peer {
		select {
		case pw.ch <- dialBackOutcome{ok: res.Ok, err: res.Error}:
		default:
		}
	}
}

// dialBackRequested: a friend asks us to connect to them from a fresh
// socket. Only addresses at the IP their connection comes from are
// dialed, so a friend can't use us to send packets elsewhere.
func (m *Manager) dialBackRequested(s *session, req *pb.DialBackRequest) {
	if time.Since(s.lastDialBack) < dialBackMinInterval {
		return
	}
	s.lastDialBack = time.Now()
	targets := dialBackTargets(s.remoteAddr, req.Addresses)
	m.mu.Lock()
	f, ok := m.friends[s.peer]
	var pub ed25519.PublicKey
	if ok {
		pub = ed25519.PublicKey(f.rec.PublicKey)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for _, t := range targets {
			err := m.dialBackTo(m.ctx, t, pub, req.Nonce)
			res := &pb.DialBackResult{Nonce: req.Nonce, Ok: err == nil}
			res.Address, _ = identity.ParseAddress(t.String())
			if err != nil {
				res.Error = closeReason(err).Error()
			}
			if s.send(&pb.Envelope{Msg: &pb.Envelope_DialBackResult{DialBackResult: res}}) != nil {
				return
			}
		}
	}()
}

// dialBackTargets keeps the requested addresses at the IP the friend's
// connection comes from (IP literals only, at most maxDialBackAddrs).
func dialBackTargets(remoteAddr string, addrs []*pb.Address) []netip.AddrPort {
	remote, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return nil
	}
	var out []netip.AddrPort
	for _, a := range addrs {
		if len(a.Ip) == 0 {
			continue
		}
		str, err := identity.FormatAddress(a)
		if err != nil {
			continue
		}
		ap, err := netip.ParseAddrPort(str)
		if err != nil || ap.Port() == 0 || ap.Addr().Unmap() != remote.Addr().Unmap() {
			continue
		}
		out = append(out, ap)
		if len(out) == maxDialBackAddrs {
			break
		}
	}
	return out
}

// dialBackTo connects to a friend from a new socket, sends the probe and
// waits for them to hang up.
func (m *Manager) dialBackTo(ctx context.Context, addr netip.AddrPort, pub ed25519.PublicKey, nonce uint64) error {
	bind := m.listenAddr().Addr()
	if !bind.IsValid() {
		return errors.New("not listening")
	}
	udp, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(bind, 0)))
	if err != nil {
		return err
	}
	tr := &quic.Transport{Conn: udp}
	defer func() {
		tr.Close()
		udp.Close()
	}()
	dctx, cancel := context.WithTimeout(ctx, dialBackDial)
	defer cancel()
	conn, err := tr.Dial(dctx, net.UDPAddrFromAddrPort(addr), m.clientTLS(pub), &quic.Config{
		HandshakeIdleTimeout: dialBackDial,
		MaxIdleTimeout:       dialBackDial,
	})
	if err != nil {
		return err
	}
	defer conn.CloseWithError(codeNormal, "")
	st, err := conn.OpenStreamSync(dctx)
	if err != nil {
		return err
	}
	if err := writeFrame(st, &pb.Envelope{Msg: &pb.Envelope_DialBackProbe{DialBackProbe: &pb.DialBackProbe{Nonce: nonce}}}); err != nil {
		return err
	}
	select {
	case <-conn.Context().Done():
	case <-time.After(3 * time.Second):
	case <-dctx.Done():
	}
	return nil
}
