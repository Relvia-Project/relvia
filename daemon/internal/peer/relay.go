// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"golang.org/x/time/rate"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Relays (see peer.proto): when no direct method connects A and its friend
// C, a friend of both (B) that relays for friends carries their traffic. A
// asks B on a new stream, B asks C on another, and B then copies bytes
// between the two streams. A and C run a QUIC connection over that path
// (relayconn.go) with the usual key pinning, so B sees only encrypted
// packets. A relayed session is a fallback: both sides keep trying direct
// connections, and a direct one replaces it.

// FeatureRelay says a friend understands relay messages (and accepts
// relayed connections). Whether it relays for others is in Reachability.
const FeatureRelay = "relay/1"

const (
	// DefaultRelayLimit is the default speed cap over all circuits we relay,
	// bytes per second.
	DefaultRelayLimit = 1 << 20

	maxRelayCircuits          = 32
	maxRelayCircuitsPerFriend = 8
	// relayOfferWait is how long B waits for C's answer, relayRequestWait
	// how long A waits for B's.
	relayOfferWait   = 8 * time.Second
	relayRequestWait = 12 * time.Second
	// relayIdle closes a circuit nothing crossed for this long (the QUIC
	// connection inside sends keep-alives every 20 s).
	relayIdle = 2 * time.Minute
	// relayEvery spaces A's relay attempts for one friend; relayUpgrade how
	// often a relayed session tries to become direct.
	relayEvery   = 30 * time.Second
	relayUpgrade = 5 * time.Minute
	// relayBurst is the speed cap's bucket size; relayBuf the copy buffer
	// (at most relayBurst).
	relayBurst = 64 << 10
	relayBuf   = 32 << 10
	// relayLinger is how long a circuit stays up after one direction ended.
	relayLinger = 5 * time.Second
)

var (
	errNoRelay      = errors.New("no friend online relays connections")
	errRelayRefused = errors.New("the relay couldn't reach them")
)

// relayLink is the relay path under a relayed session's connection.
type relayLink struct {
	by identity.PeerID // the relaying friend
	pc *relayPacketConn
	tr *quic.Transport
}

func (l *relayLink) close() {
	l.pc.Close()
	l.tr.Close()
}

// circuit is a connection we relay (B side).
type circuit struct {
	from, to identity.PeerID
	since    time.Time
	a        *quic.Stream                // to from
	c        atomic.Pointer[quic.Stream] // to to, once opened
	ctx      context.Context
	cancel   context.CancelFunc
	bytes    atomic.Int64
}

func (c *circuit) stop() {
	c.cancel()
	for _, st := range []*quic.Stream{c.a, c.c.Load()} {
		if st != nil {
			st.CancelRead(streamRefused)
			st.CancelWrite(streamRefused)
		}
	}
}

// RelayStatus is whether we relay for friends, and what we carry now.
type RelayStatus struct {
	Enabled  bool
	Limit    int64 // bytes per second, 0: no cap
	Circuits []Circuit
}

// Circuit is a connection between two friends we relay now.
type Circuit struct {
	From, To identity.PeerID
	Since    time.Time
	Bytes    int64
}

func relayRate(limit int64) rate.Limit {
	if limit <= 0 {
		return rate.Inf
	}
	return rate.Limit(limit)
}

// relayQuicConf is the QUIC configuration inside a relay: no path MTU
// discovery, since the relay stream isn't a network path.
func (m *Manager) relayQuicConf() *quic.Config {
	c := m.quicConf.Clone()
	c.DisablePathMTUDiscovery = true
	return c
}

// --- Settings ------------------------------------------------------------

// SetRelay turns relaying for friends on or off. Off closes the circuits
// we carry. Friends are told either way.
func (m *Manager) SetRelay(on bool) {
	m.mu.Lock()
	changed := m.relayOn != on
	m.relayOn = on
	var stop []*circuit
	if !on {
		// Gone from the status now; each handler's own delete, as it
		// winds down, then finds nothing to do.
		for c := range m.circuits {
			stop = append(stop, c)
			delete(m.circuits, c)
		}
	}
	m.mu.Unlock()
	for _, c := range stop {
		c.stop()
	}
	if changed {
		m.broadcastReach()
	}
	m.emit(Event{Kind: ReachabilityChanged})
}

// SetRelayLimit sets the speed cap over all circuits, bytes per second (0:
// no cap).
func (m *Manager) SetRelayLimit(limit int64) {
	m.mu.Lock()
	m.relayLimit = max(limit, 0)
	m.mu.Unlock()
	m.relayLim.SetLimit(relayRate(limit))
	m.emit(Event{Kind: ReachabilityChanged})
}

// RelayStatus reports whether we relay and the circuits we carry.
func (m *Manager) RelayStatus() RelayStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.relayStatusLocked()
}

func (m *Manager) relayStatusLocked() RelayStatus {
	st := RelayStatus{Enabled: m.relayOn, Limit: m.relayLimit, Circuits: []Circuit{}}
	for c := range m.circuits {
		st.Circuits = append(st.Circuits, Circuit{From: c.from, To: c.to, Since: c.since, Bytes: c.bytes.Load()})
	}
	slices.SortFunc(st.Circuits, func(a, b Circuit) int { return a.Since.Compare(b.Since) })
	return st
}

// --- A: asking for a relay ---------------------------------------------------

// tryRelay asks friends who relay to connect us to f, at most every
// relayEvery. tried is false when no attempt was due.
func (m *Manager) tryRelay(ctx context.Context, f *friend) (err error, tried bool) {
	m.mu.Lock()
	if time.Since(f.relayAt) < relayEvery || m.friends[f.rec.ID] != f || f.sess != nil {
		m.mu.Unlock()
		return nil, false
	}
	f.relayAt = time.Now()
	var helpers []*session
	for id, o := range m.friends {
		if s := o.sess; id != f.rec.ID && s != nil && !s.relayed() && s.has(FeatureRelay) && s.relays.Load() {
			helpers = append(helpers, s)
		}
	}
	m.mu.Unlock()
	// Lowest latency first; unmeasured last.
	slices.SortFunc(helpers, func(a, b *session) int {
		ra, rb := a.RTT(), b.RTT()
		switch {
		case ra == rb:
			return 0
		case ra == 0:
			return 1
		case rb == 0:
			return -1
		case ra < rb:
			return -1
		}
		return 1
	})

	err = errNoRelay
	for _, h := range helpers {
		if err = m.relayVia(ctx, f, h); err == nil || m.session(f.rec.ID) != nil || ctx.Err() != nil {
			err = nil
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			break
		}
		m.log.Debug("relay failed", "to", f.rec.ID.Fingerprint(), "via", h.peer.Fingerprint(), "err", err)
	}
	m.mu.Lock()
	f.relayTried, f.relayHelpers, f.relayFound = true, len(helpers), err == nil
	m.mu.Unlock()
	return err, true
}

// relayVia asks helper to relay us to f, and connects through it.
func (m *Manager) relayVia(ctx context.Context, f *friend, helper *session) error {
	m.mu.Lock()
	id, pub := f.rec.ID, ed25519.PublicKey(f.rec.PublicKey)
	m.mu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, relayRequestWait)
	defer cancel()
	st, err := helper.conn.OpenStreamSync(rctx)
	if err != nil {
		return err
	}
	st.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := writeFrame(st, &pb.Envelope{Msg: &pb.Envelope_RelayRequest{RelayRequest: &pb.RelayRequest{Target: id[:]}}}); err != nil {
		st.CancelRead(streamRefused)
		st.CancelWrite(streamRefused)
		return err
	}
	st.SetWriteDeadline(time.Time{})
	st.SetReadDeadline(time.Now().Add(relayRequestWait))
	env, err := readFrame(st)
	st.SetReadDeadline(time.Time{})
	if err != nil || !env.GetRelayAnswer().GetOk() {
		st.CancelRead(streamRefused)
		st.CancelWrite(streamRefused)
		if err != nil {
			return err
		}
		return errRelayRefused
	}

	remote := relayAddr{via: helper.peer, peer: id}
	pc := newRelayPacketConn(st, relayAddr{via: helper.peer, peer: m.opts.Identity.ID}, remote)
	link := &relayLink{by: helper.peer, pc: pc, tr: &quic.Transport{Conn: pc}}
	dctx, dcancel := context.WithTimeout(ctx, dialTimeout)
	defer dcancel()
	conn, err := link.tr.Dial(dctx, remote, m.clientTLS(pub), m.relayQuicConf())
	if err != nil {
		link.close()
		return closeReason(err)
	}
	m.watchLink(conn, link)
	if s := m.session(id); s != nil {
		// They connected meanwhile (perhaps through a relay of their own).
		conn.CloseWithError(codeNormal, "")
		return nil
	}
	return m.handshake(ctx, id, conn, "relayed", link)
}

// watchLink closes a relay path once the connection over it has ended.
func (m *Manager) watchLink(conn *quic.Conn, link *relayLink) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		select {
		case <-conn.Context().Done():
		case <-link.pc.closed():
			// The relay stream ended: end the connection now rather than
			// at its idle timeout.
			conn.CloseWithError(codeNormal, "relay closed")
		}
		link.close()
	}()
}

// --- B: relaying -------------------------------------------------------------

// relayRequested (B): a friend asks us to relay them to target, on st.
func (m *Manager) relayRequested(s *session, req *pb.RelayRequest, st *quic.Stream) {
	answer := func(w *quic.Stream, ok bool) error {
		w.SetWriteDeadline(time.Now().Add(writeTimeout))
		defer w.SetWriteDeadline(time.Time{})
		return writeFrame(w, &pb.Envelope{Msg: &pb.Envelope_RelayAnswer{RelayAnswer: &pb.RelayAnswer{Ok: ok}}})
	}
	refuse := func() {
		answer(st, false)
		st.Close()
		st.CancelRead(streamRefused)
	}
	target, err := identity.PeerIDFromBytes(req.Target)
	if err != nil {
		refuse()
		return
	}

	m.mu.Lock()
	var ts *session
	if tf, ok := m.friends[target]; ok {
		ts = tf.sess
	}
	perFriend := 0
	for c := range m.circuits {
		if c.from == s.peer {
			perFriend++
		}
	}
	ok := m.relayOn && m.ctx.Err() == nil && target != s.peer && !s.relayed() &&
		ts != nil && !ts.relayed() && ts.has(FeatureRelay) &&
		len(m.circuits) < maxRelayCircuits && perFriend < maxRelayCircuitsPerFriend
	var c *circuit
	if ok {
		c = &circuit{from: s.peer, to: target, since: time.Now(), a: st}
		c.ctx, c.cancel = context.WithCancel(m.ctx)
		m.circuits[c] = struct{}{}
	}
	m.mu.Unlock()
	if !ok {
		refuse()
		return
	}
	defer func() {
		m.mu.Lock()
		delete(m.circuits, c)
		m.mu.Unlock()
		c.stop()
		m.emit(Event{Kind: ReachabilityChanged})
	}()

	octx, cancel := context.WithTimeout(c.ctx, relayOfferWait)
	out, err := ts.conn.OpenStreamSync(octx)
	cancel()
	if err != nil {
		refuse()
		return
	}
	c.c.Store(out)
	if c.ctx.Err() != nil {
		refuse()
		return
	}
	out.SetWriteDeadline(time.Now().Add(writeTimeout))
	err = writeFrame(out, &pb.Envelope{Msg: &pb.Envelope_RelayOffer{RelayOffer: &pb.RelayOffer{From: s.peer[:]}}})
	out.SetWriteDeadline(time.Time{})
	var env *pb.Envelope
	if err == nil {
		out.SetReadDeadline(time.Now().Add(relayOfferWait))
		env, err = readFrame(out)
		out.SetReadDeadline(time.Time{})
	}
	if err != nil || !env.GetRelayAnswer().GetOk() {
		refuse()
		return
	}
	if answer(st, true) != nil {
		return
	}
	s.log.Info("relaying", "to", target.Fingerprint())
	m.emit(Event{Kind: ReachabilityChanged})
	m.splice(c)
	s.log.Info("relay ended", "to", target.Fingerprint(), "bytes", c.bytes.Load())
}

// splice copies bytes both ways between a circuit's streams, within the
// shared speed cap, until one side ends (and the other has had relayLinger
// to finish) or nothing crosses for relayIdle.
func (m *Manager) splice(c *circuit) {
	ended := make(chan struct{}, 2)
	pump := func(dst, src *quic.Stream) {
		defer func() { ended <- struct{}{} }()
		buf := make([]byte, relayBuf)
		for {
			src.SetReadDeadline(time.Now().Add(relayIdle))
			n, err := src.Read(buf)
			if n > 0 {
				if m.relayLim.WaitN(c.ctx, n) != nil {
					return
				}
				dst.SetWriteDeadline(time.Now().Add(relayIdle))
				if _, err := dst.Write(buf[:n]); err != nil {
					return
				}
				c.bytes.Add(int64(n))
				if m.opts.Relayed != nil {
					m.opts.Relayed(n)
				}
			}
			if err != nil {
				dst.Close()
				return
			}
		}
	}
	go pump(c.c.Load(), c.a)
	go pump(c.a, c.c.Load())
	select {
	case <-ended:
	case <-c.ctx.Done():
	}
	t := time.NewTimer(relayLinger)
	select {
	case <-ended:
	case <-t.C:
	case <-c.ctx.Done():
	}
	t.Stop()
	c.stop() // unblocks the other pump if it's still running
}

// --- C: accepting a relayed connection ------------------------------------

// relayOffered (C): a friend relays a connection from from, on st.
func (m *Manager) relayOffered(s *session, offer *pb.RelayOffer, st *quic.Stream) {
	answer := func(ok bool) error {
		st.SetWriteDeadline(time.Now().Add(writeTimeout))
		defer st.SetWriteDeadline(time.Time{})
		return writeFrame(st, &pb.Envelope{Msg: &pb.Envelope_RelayAnswer{RelayAnswer: &pb.RelayAnswer{Ok: ok}}})
	}
	from, err := identity.PeerIDFromBytes(offer.From)
	if err != nil {
		answer(false)
		st.Close()
		st.CancelRead(streamRefused)
		return
	}
	m.mu.Lock()
	f, ok := m.friends[from]
	accept := ok && m.ctx.Err() == nil && from != s.peer && !s.relayed() && f.sess == nil && m.relayOfferLimit.allow()
	var pub ed25519.PublicKey
	if accept {
		pub = ed25519.PublicKey(f.rec.PublicKey)
	}
	m.mu.Unlock()
	if !accept {
		answer(false)
		st.Close()
		st.CancelRead(streamRefused)
		return
	}
	if answer(true) != nil {
		st.CancelRead(streamRefused)
		st.CancelWrite(streamRefused)
		return
	}

	remote := relayAddr{via: s.peer, peer: from}
	pc := newRelayPacketConn(st, relayAddr{via: s.peer, peer: m.opts.Identity.ID}, remote)
	link := &relayLink{by: s.peer, pc: pc, tr: &quic.Transport{Conn: pc}}
	ln, err := link.tr.Listen(m.relayServerTLS(pub), m.relayQuicConf())
	if err != nil {
		link.close()
		return
	}
	actx, cancel := context.WithTimeout(m.ctx, dialTimeout)
	conn, err := ln.Accept(actx)
	cancel()
	ln.Close() // only the one connection; it stays up
	if err != nil {
		link.close()
		return
	}
	m.watchLink(conn, link)
	m.handleIncomingConn(conn, link)
}

// relayServerTLS is serverTLS for a relayed connection: only the friend the
// offer named may connect.
func (m *Manager) relayServerTLS(expected ed25519.PublicKey) *tls.Config {
	c := m.serverTLS()
	c.VerifyPeerCertificate = func(raw [][]byte, _ [][]*x509.Certificate) error {
		pub, err := identity.PeerKey(raw)
		if err != nil {
			return err
		}
		if !pub.Equal(expected) {
			return errors.New("peer presented a different key")
		}
		return nil
	}
	return c
}

// relayHelperOnline runs when a friend says it relays now: retry friends
// we couldn't reach without waiting for the next attempt.
func (m *Manager) relayHelperOnline(s *session) {
	m.mu.Lock()
	for id, f := range m.friends {
		if id != s.peer && f.sess == nil && f.lastErr != "" && !f.requestSent {
			f.relayAt = time.Time{}
			select {
			case f.wake <- struct{}{}:
			default:
			}
		}
	}
	m.mu.Unlock()
}

// --- Upgrading to a direct connection ---------------------------------------

// waitRelayed waits while f's session s is relayed. It reports true when
// it's time to try a direct connection: every relayUpgrade, and when f is
// woken (a network change, a new address). It reports false when the
// session ended or ctx is done.
func (m *Manager) waitRelayed(ctx context.Context, f *friend, s *session) bool {
	t := time.NewTimer(jitter(relayUpgrade))
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-f.wake:
		return true
	case <-s.done:
	case <-ctx.Done():
	}
	return false
}

// tryUpgrade tries to replace a relayed session with a direct connection:
// a dial, then an introduction. A direct connection replaces the relayed
// one when it registers (see preferNew).
func (m *Manager) tryUpgrade(ctx context.Context, f *friend) {
	err := m.dialFriend(ctx, f)
	if err != nil && introducible(err) {
		m.tryIntroduction(ctx, f)
	}
	if m.directSession(f.rec.ID) != nil {
		m.log.Info("relayed connection became direct", "peer", f.rec.ID.Fingerprint())
	}
}

// relayNote adds to the reason a friend is unreachable what relaying could
// do about it.
func relayNote(tried, found bool, helpers int) string {
	switch {
	case !tried || found:
		return ""
	case helpers == 0:
		return " A friend you both have could relay the connection if they turn on relaying " +
			"(Settings ▸ Network)."
	}
	return " Friends of yours who relay couldn't connect you either."
}
