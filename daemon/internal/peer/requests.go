// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// Friend requests cost a stranger nothing but a new key, so the list is
// kept from filling up for good: requests expire, one network can hold only
// a few places, and when the list is full the request that has waited
// longest without being refreshed makes room. Someone who really added us
// keeps retrying (nextRequestRetry), which keeps their request fresh.
const (
	maxPendingRequests = 100
	maxRequestsPerNet  = 3
	requestExpiry      = 28 * 24 * time.Hour
	// rejectedFor is how long someone whose request we rejected can't make
	// another: their side keeps trying, which would bring it right back.
	rejectedFor  = 7 * 24 * time.Hour
	requestSweep = time.Hour
)

// requestNet is the network a request came from, for maxRequestsPerNet:
// the /24 of an IPv4 address, the /64 of an IPv6 one. Loopback, private
// and link-local addresses have none, so a household or office sharing one
// network isn't limited.
func requestNet(addr string) (netip.Prefix, bool) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return netip.Prefix{}, false
	}
	ip := ap.Addr().Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return netip.Prefix{}, false
	}
	bits := 64
	if ip.Is4() {
		bits = 24
	}
	p, err := ip.Prefix(bits)
	return p, err == nil
}

// admitRequest decides about a new request r, given the pending ones
// (expired ones already gone). A non-empty refusal means drop it;
// otherwise evict, if set, must go first to make room.
func admitRequest(pending []store.FriendRequest, r store.FriendRequest) (evict *store.FriendRequest, refusal string) {
	if r.Via != (identity.PeerID{}) {
		same := 0
		for _, p := range pending {
			if p.Via == r.Via {
				same++
			}
		}
		if same >= maxRequestsPerVia {
			return nil, fmt.Sprintf("%d requests passed on by %s are already pending", same, r.Via.Fingerprint())
		}
	}
	if net, ok := requestNet(r.LastAddr); ok {
		same := 0
		for _, r := range pending {
			if n, ok := requestNet(r.LastAddr); ok && n == net {
				same++
			}
		}
		if same >= maxRequestsPerNet {
			return nil, fmt.Sprintf("%d requests from %s are already pending", same, net)
		}
	}
	if len(pending) < maxPendingRequests {
		return nil, ""
	}
	oldest := slices.MinFunc(pending, func(a, b store.FriendRequest) int {
		return cmp.Or(a.ReceivedAt.Compare(b.ReceivedAt), a.ID.Compare(b.ID))
	})
	return &oldest, ""
}

// errRequestRejected: we rejected this person's request lately. They get the
// same answer as for a saved request, so nothing tells them.
var errRequestRejected = errors.New("rejected lately")

// saveRequest records r unless the limits above refuse it, making room if
// the list is full. It reports whether r was saved and whether it's new, or
// returns errRequestRejected.
func (m *Manager) saveRequest(ctx context.Context, r store.FriendRequest) (saved, isNew bool, err error) {
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	// add and Block hold reqMu while they change these, so the answer
	// holds until the request is saved.
	m.mu.Lock()
	_, isFriend := m.friends[r.ID]
	refused := isFriend || m.blocked[r.ID]
	m.mu.Unlock()
	if refused {
		return false, false, nil
	}
	if _, err := m.expireRequests(ctx, r.ReceivedAt); err != nil {
		return false, false, err
	}
	pending, err := m.opts.Store.FriendRequests(ctx)
	if err != nil {
		return false, false, err
	}
	isNew = !slices.ContainsFunc(pending, func(p store.FriendRequest) bool { return p.ID == r.ID })
	if isNew {
		if rejected, err := m.opts.Store.RequestRejected(ctx, r.ID); err != nil {
			return false, true, err
		} else if rejected {
			return false, true, errRequestRejected
		}
		evict, refusal := admitRequest(pending, r)
		if refusal != "" {
			m.log.Info("dropping friend request", "peer", r.ID.Fingerprint(), "name", r.Name,
				"addr", r.LastAddr, "reason", refusal)
			return false, true, nil
		}
		if evict != nil {
			if err := m.opts.Store.DeleteFriendRequest(ctx, evict.ID); err != nil {
				return false, true, err
			}
			m.log.Info("friend request list full; dropped the one waiting longest", "peer", evict.ID.Fingerprint(),
				"name", evict.Name, "addr", evict.LastAddr, "received", evict.ReceivedAt)
		}
	}
	return true, isNew, m.opts.Store.PutFriendRequest(ctx, r)
}

// expireRequests drops requests not refreshed for requestExpiry, and forgets
// rejections after rejectedFor.
func (m *Manager) expireRequests(ctx context.Context, now time.Time) (int, error) {
	n, err := m.opts.Store.DeleteFriendRequestsBefore(ctx, now.Add(-requestExpiry))
	if n > 0 {
		m.log.Info("friend requests expired", "count", n)
		m.emit(Event{Kind: RequestsChanged})
	}
	return n, errors.Join(err, m.opts.Store.ForgetRejectionsBefore(ctx, now.Add(-rejectedFor)))
}

// sweepRequests expires requests and suggestions now and then, so they leave the list
// even when no new ones arrive.
func (m *Manager) sweepRequests() {
	defer m.wg.Done()
	t := time.NewTicker(requestSweep)
	defer t.Stop()
	for {
		m.reqMu.Lock()
		_, err := m.expireRequests(m.ctx, time.Now())
		m.reqMu.Unlock()
		err = errors.Join(err, m.expireSuggestions(time.Now()))
		if err != nil && m.ctx.Err() == nil {
			m.log.Warn("expire friend requests", "err", err)
		}
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RejectAllRequests discards every pending request and returns how many
// there were.
func (m *Manager) RejectAllRequests(ctx context.Context) (int, error) {
	m.reqMu.Lock()
	pending, err := m.opts.Store.FriendRequests(ctx)
	if err != nil {
		m.reqMu.Unlock()
		return 0, err
	}
	now := time.Now()
	n, err := m.opts.Store.RejectFriendRequests(ctx, now)
	if err == nil {
		m.mu.Lock()
		for _, r := range pending {
			m.raiseRequestFloorLocked(r.ID, now)
		}
		m.mu.Unlock()
	}
	m.reqMu.Unlock()
	if n > 0 {
		m.emit(Event{Kind: RequestsChanged})
	}
	return n, err
}

// noteRequestFlood logs, at most once a minute, that friend requests are
// arriving faster than the rate limit lets through.
func (m *Manager) noteRequestFlood() {
	now := time.Now().UnixNano()
	last := m.floodLogged.Load()
	if now-last < int64(time.Minute) || !m.floodLogged.CompareAndSwap(last, now) {
		return
	}
	m.log.Info("friend requests are arriving too fast; dropping some")
}
