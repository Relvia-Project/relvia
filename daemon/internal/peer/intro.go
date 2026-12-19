// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Introductions (see peer.proto): A can't reach its friend C, so it asks
// the friends it's connected to (B) to introduce them. B passes the request
// to C only if C is its friend and online; C accepts only if it trusts A.
// C then dials A while B tells A where C is, and A dials C: each side's
// outgoing packets open its own NAT for the other's (UDP hole punching).

const (
	// introEvery spaces A's attempts for one friend.
	introEvery = 30 * time.Second
	// introWait is how long A waits for its helpers' replies.
	introWait = 10 * time.Second
	// introRelayTTL is how long B waits for C's answer.
	introRelayTTL  = 8 * time.Second
	maxIntroRelays = 64
	// Requests B relays and offers C accepts, across all friends.
	introBurst    = 20
	introInterval = 3 * time.Second
)

var errNoIntroduction = errors.New("no friend online could introduce you")

// introRelay is a request B has passed on and waits on C's answer for.
type introRelay struct {
	from      identity.PeerID
	fromNonce uint64
	target    identity.PeerID
	timer     *time.Timer
}

// introResponse is a reply A received, with the friend that sent it.
type introResponse struct {
	from  identity.PeerID
	reply *pb.IntroReply
}

// introducible reports whether a failed dial is worth an introduction:
// not when the friend answered and refused us.
func introducible(err error) bool {
	return !errors.Is(err, errRequestRecorded) && !errors.Is(err, errNotFriends) && !errors.Is(err, errDuplicate)
}

// tryIntroduction asks online friends to introduce us to f, at most every
// introEvery. tried is false when no attempt was due or possible.
func (m *Manager) tryIntroduction(ctx context.Context, f *friend) (err error, tried bool) {
	m.mu.Lock()
	if !m.introductions || time.Since(f.introAt) < introEvery || m.friends[f.rec.ID] != f {
		m.mu.Unlock()
		return nil, false
	}
	f.introAt = time.Now()
	var helpers []*session
	for id, o := range m.friends {
		if id != f.rec.ID && o.sess != nil && !o.sess.relayed() && o.sess.has(FeatureIntro) {
			helpers = append(helpers, o.sess)
		}
	}
	m.mu.Unlock()

	err = m.introduce(ctx, f, helpers)
	m.mu.Lock()
	f.introTried = true
	f.introFound = err == nil
	m.mu.Unlock()
	return err, true
}

func (m *Manager) introduce(ctx context.Context, f *friend, helpers []*session) error {
	if len(helpers) == 0 {
		return errNoIntroduction
	}
	target := f.rec.ID
	nonce := randUint64()
	ch := make(chan introResponse, len(helpers))
	m.mu.Lock()
	m.introWaits[nonce] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.introWaits, nonce)
		m.mu.Unlock()
	}()

	env := &pb.Envelope{Msg: &pb.Envelope_IntroRequest{IntroRequest: &pb.IntroRequest{
		Nonce: nonce, Target: target[:], Addresses: identity.AddressesToProto(m.Addresses()),
	}}}
	for _, h := range helpers {
		go h.send(env)
	}
	t := time.NewTimer(introWait)
	defer t.Stop()
	var lastErr error = errNoIntroduction
	for pending := len(helpers); pending > 0; {
		select {
		case r := <-ch:
			pending--
			addrs := identity.AddressesFromProto(r.reply.Addresses)
			if !r.reply.Ok || len(addrs) == 0 {
				continue
			}
			m.log.Debug("introduced", "to", target.Fingerprint(), "by", r.from.Fingerprint(), "addrs", addrs)
			m.mu.Lock()
			f.introBy, f.introByAt = r.from, time.Now()
			m.mu.Unlock()
			err := m.dialAddrs(ctx, f, addrs, "introduced", "")
			if err == nil || m.directSession(target) != nil {
				m.markIntroduced(target, r.from)
				return nil
			}
			lastErr = err
		case <-t.C:
			pending = 0
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if m.directSession(target) != nil {
		// C's punch reached us even though ours didn't reach C.
		return nil
	}
	return lastErr
}

// markIntroduced labels a live session as made through an introduction.
func (m *Manager) markIntroduced(target, by identity.PeerID) {
	m.mu.Lock()
	if f, ok := m.friends[target]; ok && f.sess != nil && f.sess.via != "lan" && !f.sess.relayed() {
		f.sess.via, f.sess.introducedBy = "introduced", by
	}
	m.mu.Unlock()
	m.emit(Event{Kind: FriendChanged, ID: target})
}

// countFailure records an attempt that failed every method.
func (m *Manager) countFailure(f *friend) {
	m.mu.Lock()
	if m.friends[f.rec.ID] != f || f.sess != nil {
		m.mu.Unlock()
		return
	}
	f.rec.ReachFails++
	n := f.rec.ReachFails
	m.mu.Unlock()
	_ = m.opts.Store.SetFriendFails(m.ctx, f.rec.ID, n)
}

// introRequested (B): pass A's request on to C.
func (m *Manager) introRequested(s *session, req *pb.IntroRequest) {
	no := func() {
		go s.send(&pb.Envelope{Msg: &pb.Envelope_IntroReply{IntroReply: &pb.IntroReply{
			Nonce: req.Nonce, Target: req.Target,
		}}})
	}
	target, err := identity.PeerIDFromBytes(req.Target)
	if err != nil {
		return
	}
	m.mu.Lock()
	tf, ok := m.friends[target]
	var ts *session
	if ok {
		ts = tf.sess
	}
	// Over a relay neither side's address is known.
	if !m.introductions || target == s.peer || ts == nil || !ts.has(FeatureIntro) || s.relayed() || ts.relayed() ||
		len(m.relays) >= maxIntroRelays || !m.introLimit.allow() {
		m.mu.Unlock()
		no()
		return
	}
	bn := randUint64()
	rel := &introRelay{from: s.peer, fromNonce: req.Nonce, target: target}
	m.relays[bn] = rel
	rel.timer = time.AfterFunc(introRelayTTL, func() {
		if m.takeRelay(bn) != nil {
			no()
		}
	})
	m.mu.Unlock()

	// The address A's connection comes from is the one most likely to
	// work: C's packets to it open the way for A's.
	addrs := prependAddr(s.remoteAddr, identity.AddressesFromProto(req.Addresses))
	// A starts dialing when C's answer has gone C -> B -> A: about half of
	// each round trip.
	startAfter := min((s.pathRTT()+ts.pathRTT())/2, maxPunchDelay)
	go ts.send(&pb.Envelope{Msg: &pb.Envelope_IntroOffer{IntroOffer: &pb.IntroOffer{
		Nonce: bn, From: s.peer[:], Addresses: identity.AddressesToProto(addrs),
		StartAfterMs: uint32(startAfter.Milliseconds()),
	}}})
}

// maxPunchDelay caps how long C waits before punching.
const maxPunchDelay = 3 * time.Second

func (m *Manager) takeRelay(nonce uint64) *introRelay {
	m.mu.Lock()
	defer m.mu.Unlock()
	rel := m.relays[nonce]
	delete(m.relays, nonce)
	return rel
}

// takeAnsweredRelay is takeRelay for an answer from by: nil, and the relay
// kept, unless by is the friend it was sent to. Another friend can't use
// up the relay by guessing or replaying its nonce.
func (m *Manager) takeAnsweredRelay(nonce uint64, by identity.PeerID) *introRelay {
	m.mu.Lock()
	defer m.mu.Unlock()
	rel := m.relays[nonce]
	if rel == nil || rel.target != by {
		return nil
	}
	delete(m.relays, nonce)
	return rel
}

func prependAddr(first string, rest []string) []string {
	out := []string{first}
	for _, a := range rest {
		if a != first && len(out) < identity.MaxAddresses {
			out = append(out, a)
		}
	}
	return out
}

// introOffered (C): a friend says A wants to connect.
func (m *Manager) introOffered(s *session, offer *pb.IntroOffer) {
	from, err := identity.PeerIDFromBytes(offer.From)
	if err != nil {
		return
	}
	m.mu.Lock()
	f, ok := m.friends[from]
	// A relayed session is worth replacing with a direct one.
	accept := m.introductions && ok && (f.sess == nil || f.sess.relayed()) && from != s.peer &&
		!s.relayed() && m.introLimit.allow()
	if accept {
		f.introBy, f.introByAt = s.peer, time.Now()
	}
	m.mu.Unlock()
	ans := &pb.IntroAnswer{Nonce: offer.Nonce, Ok: accept}
	if accept {
		ans.Addresses = identity.AddressesToProto(m.Addresses())
	}
	go s.send(&pb.Envelope{Msg: &pb.Envelope_IntroAnswer{IntroAnswer: ans}})
	if !accept {
		return
	}
	addrs := identity.AddressesFromProto(offer.Addresses)
	m.log.Debug("introduction accepted", "from", from.Fingerprint(), "by", s.peer.Fingerprint(), "addrs", addrs)
	m.wg.Add(1)
	delay := min(time.Duration(offer.StartAfterMs)*time.Millisecond, maxPunchDelay)
	go func() {
		defer m.wg.Done()
		// Punch: our packets to A open our NAT for A's. Start when A does,
		// so that neither side's first packet reaches the other's NAT before
		// that side's own packet has left it.
		if delay > 0 {
			t := time.NewTimer(delay)
			select {
			case <-t.C:
			case <-m.ctx.Done():
				t.Stop()
				return
			}
		}
		if m.directSession(from) != nil {
			m.markIntroduced(from, s.peer)
			return
		}
		err := m.dialAddrs(m.ctx, f, addrs, "introduced", "")
		if err == nil || m.directSession(from) != nil {
			m.markIntroduced(from, s.peer)
		}
	}()
}

// introAnswered (B): pass C's answer back to A.
func (m *Manager) introAnswered(s *session, ans *pb.IntroAnswer) {
	rel := m.takeAnsweredRelay(ans.Nonce, s.peer)
	if rel == nil {
		return
	}
	rel.timer.Stop()
	fs := m.session(rel.from)
	if fs == nil {
		return
	}
	reply := &pb.IntroReply{Nonce: rel.fromNonce, Target: rel.target[:], Ok: ans.Ok}
	if ans.Ok {
		addrs := prependAddr(s.remoteAddr, identity.AddressesFromProto(ans.Addresses))
		reply.Addresses = identity.AddressesToProto(addrs)
	}
	go fs.send(&pb.Envelope{Msg: &pb.Envelope_IntroReply{IntroReply: reply}})
}

// introReplied (A): a helper's answer.
func (m *Manager) introReplied(s *session, reply *pb.IntroReply) {
	m.mu.Lock()
	ch := m.introWaits[reply.Nonce]
	m.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- introResponse{from: s.peer, reply: reply}:
	default:
	}
}
