// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Friend suggestions (see peer.proto): B introduces its friend A to other
// friends of its own. B sends A their names and keys. If A's user agrees to
// someone, A adds them, without any address, and the usual way for a friend
// who can't be reached takes over: B passes A's request on (forward.go).
// Elsewhere in this package an introduction is what helps two people who
// are friends already to connect (intro.go).

// FeatureSuggest in Hello means a node takes friend suggestions.
const FeatureSuggest = "suggest/1"

const (
	// maxSuggested limits the people in one suggestion, and those waiting
	// for an answer who were suggested by one friend.
	maxSuggested = 200
	// suggestBurst and suggestInterval limit the suggestions taken from one
	// connection. One over the limit gets no answer, so it's sent again
	// when the friend next connects.
	suggestBurst    = 20
	suggestInterval = 3 * time.Second
	// suggestWait is how long B waits for A's answer.
	suggestWait = 10 * time.Second
)

var (
	// ErrIntroductionsOff is returned by Introduce when we don't pass
	// requests on, as nothing would come of it.
	ErrIntroductionsOff = errors.New("introductions are turned off in the network settings")
	// ErrNeverConnected is returned by Introduce for someone who may not
	// have added us.
	ErrNeverConnected = errors.New("you haven't been connected to one of these friends yet")
	// ErrSuggestVersion is returned by Introduce for a friend whose
	// version doesn't know suggestions.
	ErrSuggestVersion = errors.New("their Relvia is too old to be introduced to others; they need to update")
	// ErrNoRequests is returned by Introduce for a friend who takes no
	// friend requests.
	ErrNoRequests = errors.New("they aren't accepting friend requests")
	// ErrBadIntroduction is returned by Introduce for an unusable list.
	ErrBadIntroduction = errors.New("choose between 1 and 200 other friends to introduce them to")
)

// Introduce (B) suggests targets to a friend. It reports whether the friend
// has the suggestion now; otherwise they get it when they next connect.
func (m *Manager) Introduce(ctx context.Context, friend identity.PeerID, targets []identity.PeerID, note string) (delivered bool, err error) {
	targets = slices.Clone(targets)
	slices.SortFunc(targets, identity.PeerID.Compare)
	targets = slices.Compact(targets)
	if len(targets) == 0 || len(targets) > maxSuggested || slices.Contains(targets, friend) {
		return false, ErrBadIntroduction
	}
	note = identity.CleanText(note)
	err = func() error {
		// Under opMu, so none of them is removed before this is saved.
		m.opMu.Lock()
		defer m.opMu.Unlock()
		if err := m.canIntroduce(friend, targets); err != nil {
			return err
		}
		return m.opts.Store.PutIntroductions(ctx, friend, targets, note, time.Now())
	}()
	if err != nil {
		return false, err
	}
	// Saved first: if they connect about now, either this finds the session
	// or the session's start finds what was saved.
	for range 2 {
		s := m.session(friend)
		if s == nil {
			break
		}
		if !s.has(FeatureSuggest) {
			err = ErrSuggestVersion
		} else if saved, answered := m.suggest(ctx, s, targets, note); saved {
			return true, nil
		} else if answered {
			err = ErrNoRequests
		} else {
			continue // the connection may have been replaced by another
		}
		return false, errors.Join(err, m.opts.Store.DeleteIntroductions(ctx, friend, targets))
	}
	return false, nil
}

// canIntroduce (B) checks that we know everyone involved. Someone we have
// never been connected to may not consider us a friend at all.
func (m *Manager) canIntroduce(friend identity.PeerID, targets []identity.PeerID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.introductions {
		return ErrIntroductionsOff
	}
	for _, id := range append([]identity.PeerID{friend}, targets...) {
		f, ok := m.friends[id]
		if !ok {
			return ErrNotFound
		}
		if f.rec.LastSeenAt.IsZero() {
			return ErrNeverConnected
		}
	}
	return nil
}

// suggest (B) sends targets to the friend at s and waits for the answer.
func (m *Manager) suggest(ctx context.Context, s *session, targets []identity.PeerID, note string) (saved, answered bool) {
	msg := &pb.FriendSuggestion{Nonce: randUint64(), Note: note}
	ch := make(chan bool, 1)
	m.mu.Lock()
	for _, id := range targets {
		// The name they chose: our nickname for them is our business.
		if f, ok := m.friends[id]; ok {
			msg.People = append(msg.People, &pb.SuggestedPeer{PublicKey: f.rec.PublicKey, DisplayName: f.rec.Name})
		}
	}
	m.suggestWaits[msg.Nonce] = forwardWaiter{helper: s.peer, ch: ch}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.suggestWaits, msg.Nonce)
		m.mu.Unlock()
	}()
	go s.send(&pb.Envelope{Msg: &pb.Envelope_FriendSuggestion{FriendSuggestion: msg}})
	t := time.NewTimer(suggestWait)
	defer t.Stop()
	select {
	case saved = <-ch:
	case <-t.C:
		return false, false
	case <-s.done:
		return false, false
	case <-ctx.Done():
		return false, false
	}
	if saved {
		if err := m.opts.Store.IntroductionsSent(m.ctx, s.peer, targets, time.Now()); err != nil {
			m.log.Error("save introductions", "err", err)
		}
		m.log.Info("friend introduced", "peer", s.peer.Fingerprint(), "to", len(msg.People))
	}
	return saved, true
}

// sendIntroductions (B) sends a friend who just connected what waits for
// them.
func (m *Manager) sendIntroductions(s *session) {
	if !s.has(FeatureSuggest) {
		return
	}
	m.mu.Lock()
	on := m.introductions
	m.mu.Unlock()
	if !on {
		return
	}
	list, err := m.opts.Store.UnsentIntroductions(m.ctx, s.peer)
	if err != nil {
		if m.ctx.Err() == nil {
			m.log.Error("load introductions", "err", err)
		}
		return
	}
	for len(list) > 0 {
		// One message per note.
		note := list[0].Note
		var targets []identity.PeerID
		list = slices.DeleteFunc(list, func(i store.Introduction) bool {
			if i.Note != note || len(targets) == maxSuggested {
				return false
			}
			targets = append(targets, i.Target)
			return true
		})
		// Refused ones stay, in case they turn requests on again.
		if _, answered := m.suggest(m.ctx, s, targets, note); !answered {
			return
		}
	}
}

// suggestionReplied (B): the friend's answer to a suggestion.
func (m *Manager) suggestionReplied(s *session, msg *pb.FriendSuggestionReply) {
	m.mu.Lock()
	w, ok := m.suggestWaits[msg.Nonce]
	m.mu.Unlock()
	if !ok || w.helper != s.peer {
		return
	}
	select {
	case w.ch <- msg.Saved:
	default:
	}
}

// parseSuggestion (A) decodes the people in a suggestion, leaving out
// invalid and repeated keys.
func parseSuggestion(msg *pb.FriendSuggestion, by identity.PeerID, now time.Time) []store.Suggestion {
	note := identity.CleanText(msg.Note)
	seen := make(map[identity.PeerID]bool)
	var out []store.Suggestion
	for _, p := range msg.People[:min(len(msg.People), maxSuggested)] {
		if len(p.GetPublicKey()) != ed25519.PublicKeySize {
			continue
		}
		id := identity.IDFromKey(p.PublicKey)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, store.Suggestion{
			ID: id, By: by, PublicKey: p.PublicKey, Name: identity.CleanName(p.DisplayName),
			Note: note, ReceivedAt: now.UTC(),
		})
	}
	return out
}

// suggestionReceived (A): a friend suggests people to add.
func (m *Manager) suggestionReceived(s *session, msg *pb.FriendSuggestion) {
	if !s.suggestLimit.allow() {
		m.log.Debug("ignored a friend suggestion: too many", "by", s.peer.Fingerprint())
		return
	}
	reply := func(saved bool) {
		go s.send(&pb.Envelope{Msg: &pb.Envelope_FriendSuggestionReply{FriendSuggestionReply: &pb.FriendSuggestionReply{
			Nonce: msg.Nonce, Saved: saved,
		}}})
	}
	if !m.AcceptRequests() {
		reply(false)
		return
	}
	list := parseSuggestion(msg, s.peer, time.Now())
	n, err := m.saveSuggestions(s.peer, list)
	if err != nil {
		// No answer: they'll send it again.
		m.log.Error("store friend suggestions", "err", err)
		return
	}
	// Not how many were saved: who we know or blocked isn't theirs to know.
	reply(true)
	if n > 0 {
		m.log.Info("friends suggested", "by", s.peer.Fingerprint(), "count", n)
		m.emit(Event{Kind: SuggestionsChanged, ID: s.peer})
	}
}

// saveSuggestions (A) saves the people in list we don't know yet, and
// returns how many those are.
func (m *Manager) saveSuggestions(by identity.PeerID, list []store.Suggestion) (int, error) {
	// add, Block and RemoveFriend hold reqMu while they change these.
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	m.mu.Lock()
	_, known := m.friends[by]
	list = slices.DeleteFunc(list, func(g store.Suggestion) bool {
		_, isFriend := m.friends[g.ID]
		return isFriend || m.blocked[g.ID] || g.ID == m.opts.Identity.ID
	})
	m.mu.Unlock()
	if !known || len(list) == 0 {
		return 0, nil
	}
	return len(list), m.opts.Store.PutSuggestions(m.ctx, by, list, maxSuggested)
}

// AcceptSuggestions (A) adds people our friends suggested, and sends them a
// friend request with message through the friend who did. It returns how
// many were added; those no longer suggested are skipped.
func (m *Manager) AcceptSuggestions(ctx context.Context, ids []identity.PeerID, message string) (int, error) {
	list, err := m.opts.Store.Suggestions(ctx)
	if err != nil {
		return 0, err
	}
	message = identity.CleanText(message)
	added := 0
	for _, id := range ids {
		var pick *store.Suggestion
		for i, g := range list {
			// The newest, but rather by someone who can pass it on now.
			if g.ID == id && (pick == nil || m.session(pick.By) == nil && m.session(g.By) != nil) {
				pick = &list[i]
			}
		}
		if pick == nil {
			continue
		}
		rec := store.Friend{
			ID: id, PublicKey: pick.PublicKey, Name: pick.Name, AddedAt: time.Now().UTC(),
			SuggestedBy: pick.By, RequestMessage: message,
		}
		// If they asked us in the meantime, we know where they are.
		if r, err := m.opts.Store.FriendRequest(ctx, id); err == nil {
			rec.Addresses, rec.LastAddr = r.Addresses, r.LastAddr
		} else if !errors.Is(err, store.ErrNotFound) {
			return added, err
		}
		if _, err := m.add(ctx, rec); errors.Is(err, ErrExists) {
			continue
		} else if err != nil {
			return added, err
		}
		added++
	}
	return added, nil
}

// DismissSuggestions (A) drops suggested people. Nobody is told.
func (m *Manager) DismissSuggestions(ctx context.Context, ids []identity.PeerID) error {
	if err := m.opts.Store.DeleteSuggestions(ctx, ids); err != nil {
		return err
	}
	m.emit(Event{Kind: SuggestionsChanged})
	return nil
}

// expireSuggestions drops suggestions, and introductions of our own, as old
// as requests may get.
func (m *Manager) expireSuggestions(now time.Time) error {
	n, err := m.opts.Store.DeleteSuggestionsBefore(m.ctx, now.Add(-requestExpiry))
	if n > 0 {
		m.emit(Event{Kind: SuggestionsChanged})
	}
	return errors.Join(err, m.opts.Store.DeleteIntroductionsBefore(m.ctx, now.Add(-requestExpiry)))
}

// wakeSuggestedLocked (A) retries the people by suggested, now that by is
// connected and can pass our requests on. Called with mu held.
func (m *Manager) wakeSuggestedLocked(by identity.PeerID) {
	for _, f := range m.friends {
		if f.rec.SuggestedBy == by && f.sess == nil && f.rec.LastSeenAt.IsZero() {
			select {
			case f.wake <- struct{}{}:
			default:
			}
		}
	}
}
