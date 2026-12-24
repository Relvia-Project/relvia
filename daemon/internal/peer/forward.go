// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Friend requests through a mutual friend (see peer.proto). A friend
// request normally needs a direct connection, so when A has added C but
// can't reach C, A asks the friends it's connected to (B) to pass its
// signed request on. B passes on only A's own request, and only to C if C
// is B's friend too; C treats it like a direct request, marked as coming
// via B. Once C accepts, A and C are friends, and introductions and relays
// through B work for them like for any other friends.

// FeatureRequest in Hello means a node passes friend requests on for its
// friends and accepts ones passed on to it.
const FeatureRequest = "request/1"

const (
	// forwardEvery spaces A's attempts for one friend. Below the shortest
	// retry after a request is delivered (jitter(requestRetry)), so every
	// retry refreshes the request at C.
	forwardEvery = requestRetry / 3
	// forwardWait is how long A waits for each helper's answer.
	forwardWait = 10 * time.Second
	// forwardTTL is how long B waits for C's answer.
	forwardTTL = 8 * time.Second
	// forwardPairEvery: B passes on at most one request from A to C in
	// this time.
	forwardPairEvery = forwardEvery / 2
	maxForwards      = 64
	// requestFresh is how far a signed request's time may be from C's
	// clock: in the past (it's being replayed) or the future (skew).
	requestFresh = 10 * time.Minute
	// maxRequestsPerVia limits the pending requests that came through one
	// friend, so one friend can't fill the list.
	maxRequestsPerVia = 10
)

// forwardedError means our request was passed on and saved at the friend,
// like errRequestRecorded for a direct connection.
type forwardedError struct{ by identity.PeerID }

func (e *forwardedError) Error() string   { return errRequestRecorded.Error() }
func (e *forwardedError) Is(t error) bool { return t == errRequestRecorded }

// pendingForward is a request B has passed on and waits on C's answer for.
type pendingForward struct {
	from      identity.PeerID
	fromNonce uint64
	target    identity.PeerID
	timer     *time.Timer
}

// forwardWaiter is A waiting for one helper's answer.
type forwardWaiter struct {
	helper identity.PeerID
	ch     chan bool
}

// tryForwardRequest (A) asks online friends to pass our request on to f, a
// friend we have never connected to. It returns a *forwardedError when one
// did, and nil otherwise (nothing due, nobody to ask, or nobody could).
func (m *Manager) tryForwardRequest(ctx context.Context, f *friend) error {
	m.mu.Lock()
	if m.friends[f.rec.ID] != f || f.sess != nil || !f.rec.LastSeenAt.IsZero() || time.Since(f.forwardAt) < forwardEvery {
		m.mu.Unlock()
		return nil
	}
	f.forwardAt = time.Now()
	suggestedBy, message := f.rec.SuggestedBy, f.rec.RequestMessage
	var helpers []*session
	for id, o := range m.friends {
		if id != f.rec.ID && o.sess != nil && o.sess.has(FeatureRequest) {
			helpers = append(helpers, o.sess)
		}
	}
	m.mu.Unlock()
	if len(helpers) == 0 {
		return nil
	}
	// Whoever suggested them first: the others needn't know whom we add.
	slices.SortStableFunc(helpers, func(a, b *session) int {
		return cmp.Compare(btoi(b.peer == suggestedBy), btoi(a.peer == suggestedBy))
	})
	target := f.rec.ID
	req, err := m.opts.Identity.SignRequest(m.Name(), m.Addresses(), target, message, time.Now())
	if err != nil {
		m.log.Warn("sign friend request", "err", err)
		return nil
	}
	for _, h := range helpers {
		if m.askForward(ctx, h, target, req) {
			m.log.Info("friend request passed on", "to", target.Fingerprint(), "by", h.peer.Fingerprint())
			return &forwardedError{by: h.peer}
		}
		if ctx.Err() != nil || m.session(target) != nil {
			return nil
		}
	}
	return nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// askForward (A) asks helper h to pass req on to target and waits for the
// answer.
func (m *Manager) askForward(ctx context.Context, h *session, target identity.PeerID, req *pb.SignedRequest) bool {
	nonce := randUint64()
	ch := make(chan bool, 1)
	m.mu.Lock()
	m.forwardWaits[nonce] = forwardWaiter{helper: h.peer, ch: ch}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.forwardWaits, nonce)
		m.mu.Unlock()
	}()
	go h.send(&pb.Envelope{Msg: &pb.Envelope_RequestForward{RequestForward: &pb.RequestForward{
		Nonce: nonce, Target: target[:], Request: req,
	}}})
	t := time.NewTimer(forwardWait)
	defer t.Stop()
	select {
	case ok := <-ch:
		return ok
	case <-t.C:
	case <-h.done:
	case <-ctx.Done():
	}
	return false
}

// forwardRequested (B): a friend asks us to pass its request on.
func (m *Manager) forwardRequested(s *session, msg *pb.RequestForward) {
	no := func() {
		go s.send(&pb.Envelope{Msg: &pb.Envelope_RequestForwardReply{RequestForwardReply: &pb.RequestForwardReply{
			Nonce: msg.Nonce,
		}}})
	}
	target, ok := forwardable(msg, s.peer)
	if !ok {
		m.log.Debug("not passing on a friend request", "from", s.peer.Fingerprint(), "reason", "not their own request for that friend")
		no()
		return
	}
	// Did we suggest target to them?
	intro, err := m.opts.Store.Introduction(m.ctx, s.peer, target)
	introduced := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		m.log.Warn("look up introduction", "err", err)
	}
	now := time.Now()
	pair := [2]identity.PeerID{s.peer, target}
	m.mu.Lock()
	var ts *session
	if tf, ok := m.friends[target]; ok {
		ts = tf.sess
	}
	ok = m.introductions && target != s.peer && ts != nil && ts.has(FeatureRequest) &&
		len(m.forwards) < maxForwards && now.Sub(m.forwardPairs[pair]) >= forwardPairEvery && m.forwardLimit.allow()
	if !ok {
		m.mu.Unlock()
		m.log.Debug("not passing on a friend request", "from", s.peer.Fingerprint(), "to", target.Fingerprint())
		no()
		return
	}
	if len(m.forwardPairs) >= maxForwards {
		for p, at := range m.forwardPairs {
			if now.Sub(at) >= forwardPairEvery {
				delete(m.forwardPairs, p)
			}
		}
	}
	m.forwardPairs[pair] = now
	bn := randUint64()
	fw := &pendingForward{from: s.peer, fromNonce: msg.Nonce, target: target}
	m.forwards[bn] = fw
	fw.timer = time.AfterFunc(forwardTTL, func() {
		if m.takeForward(bn, target) != nil {
			no()
		}
	})
	m.mu.Unlock()
	m.log.Debug("passing on a friend request", "from", s.peer.Fingerprint(), "to", target.Fingerprint())
	go ts.send(&pb.Envelope{Msg: &pb.Envelope_ForwardedRequest{ForwardedRequest: &pb.ForwardedRequest{
		Nonce: bn, Request: msg.Request, Introduced: introduced, Note: intro.Note,
	}}})
}

// forwardable (B) checks that msg carries from's own request, signed for
// the friend it names, and returns that friend. We vouch for the people we
// know, never for whoever they'd like to bring along.
func forwardable(msg *pb.RequestForward, from identity.PeerID) (identity.PeerID, bool) {
	target, err := identity.PeerIDFromBytes(msg.Target)
	if err != nil {
		return target, false
	}
	sr, err := identity.ParseSignedRequest(msg.Request)
	if err != nil || sr.ID != from || sr.Target != target {
		return target, false
	}
	return target, true
}

// takeForward removes and returns the pending forward with nonce, if it
// was sent to by: another friend can't answer it by guessing or replaying
// its nonce.
func (m *Manager) takeForward(nonce uint64, by identity.PeerID) *pendingForward {
	m.mu.Lock()
	defer m.mu.Unlock()
	fw := m.forwards[nonce]
	if fw == nil || fw.target != by {
		return nil
	}
	delete(m.forwards, nonce)
	return fw
}

// forwardReplied: C's answer to us as B, or B's answer to us as A.
func (m *Manager) forwardReplied(s *session, msg *pb.RequestForwardReply) {
	if fw := m.takeForward(msg.Nonce, s.peer); fw != nil {
		fw.timer.Stop()
		if fs := m.session(fw.from); fs != nil {
			go fs.send(&pb.Envelope{Msg: &pb.Envelope_RequestForwardReply{RequestForwardReply: &pb.RequestForwardReply{
				Nonce: fw.fromNonce, Delivered: msg.Delivered,
			}}})
		}
		return
	}
	m.mu.Lock()
	w, ok := m.forwardWaits[msg.Nonce]
	m.mu.Unlock()
	if !ok || w.helper != s.peer {
		return
	}
	select {
	case w.ch <- msg.Delivered:
	default:
	}
}

// forwardedRequestReceived (C): a friend passes on someone's request.
func (m *Manager) forwardedRequestReceived(s *session, msg *pb.ForwardedRequest) {
	reply := func(delivered bool) {
		go s.send(&pb.Envelope{Msg: &pb.Envelope_RequestForwardReply{RequestForwardReply: &pb.RequestForwardReply{
			Nonce: msg.Nonce, Delivered: delivered,
		}}})
	}
	refuse := func(reason string, id identity.PeerID) {
		m.log.Debug("refused a friend request passed on by a friend", "peer", id.Fingerprint(),
			"by", s.peer.Fingerprint(), "reason", reason)
		reply(false)
	}
	sr, err := identity.ParseSignedRequest(msg.Request)
	if err != nil {
		refuse(err.Error(), identity.PeerID{})
		return
	}
	now := time.Now()
	if reason := m.forwardedRefusal(sr, s.peer, now); reason != "" {
		refuse(reason, sr.ID)
		return
	}
	r := store.FriendRequest{
		ID:         sr.ID,
		PublicKey:  sr.PublicKey,
		Name:       sr.DisplayName,
		Addresses:  sr.Addresses,
		ReceivedAt: now.UTC(),
		Via:        s.peer,
		Introduced: msg.Introduced,
		Message:    sr.Message,
	}
	if msg.Introduced {
		r.Note = identity.CleanText(msg.Note)
	}
	saved, isNew, err := m.saveRequest(m.ctx, r)
	if errors.Is(err, errRequestRejected) {
		m.log.Debug("ignored a friend request rejected before", "peer", sr.ID.Fingerprint(), "via", s.peer.Fingerprint())
		reply(true)
		return
	}
	if err != nil {
		m.log.Error("store friend request", "err", err)
	}
	reply(saved && err == nil)
	if !saved || err != nil {
		return
	}
	if isNew {
		m.log.Info("friend request received", "peer", sr.ID.Fingerprint(), "name", r.Name, "via", s.peer.Fingerprint())
	}
	m.emit(Event{Kind: RequestsChanged, ID: sr.ID})
}

// forwardedRefusal (C) says why we refuse sr, passed on by via, or ""
// to save it. Whether they're a friend already, and the list's limits, are
// saveRequest's to check.
func (m *Manager) forwardedRefusal(sr *identity.SignedRequest, via identity.PeerID, now time.Time) string {
	switch {
	case sr.Target != m.opts.Identity.ID:
		return "not for us"
	case sr.ID == m.opts.Identity.ID || sr.ID == via:
		return "from us or from the friend passing it on"
	case sr.SignedAt.Before(now.Add(-requestFresh)) || sr.SignedAt.After(now.Add(requestFresh)):
		return "signed too long ago, or the clocks differ too much"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	floor, hasFloor := m.requestFloor[sr.ID]
	switch {
	case !m.acceptRequests:
		return "friend requests are off"
	case m.blocked[sr.ID]:
		return "blocked"
	case hasFloor && !sr.SignedAt.After(floor):
		// Signed before we turned them down (or removed them): a replay.
		return "signed before their last request was handled"
	}
	return ""
}

// raiseRequestFloorLocked (C) refuses requests from id signed before now,
// once we have turned down or removed them: a friend replaying an earlier
// request mustn't bring it back. Old entries are dropped, as requests that
// old are refused anyway. Called with mu held.
func (m *Manager) raiseRequestFloorLocked(id identity.PeerID, now time.Time) {
	for p, at := range m.requestFloor {
		if now.Sub(at) > requestFresh {
			delete(m.requestFloor, p)
		}
	}
	m.requestFloor[id] = now
}
