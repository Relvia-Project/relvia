// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"sync"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

const (
	// DefaultUploadSlots is how many chunks are sent at once (to all
	// friends) unless set.
	DefaultUploadSlots = 16
	// maxQueued requests per friend wait for a slot; more are refused as
	// busy.
	maxQueued = 64
	// queueWait is how long a request waits for a slot before it's
	// refused as busy (well within the requester's read timeout).
	queueWait = 15 * time.Second
)

// slots shares upload slots fairly among friends: while several friends
// want slots, each may hold at most an equal share, and freed slots go
// round-robin to friends with requests waiting. So one friend with a deep
// pipeline can't starve the others.
type slots struct {
	mu      sync.Mutex
	max     int
	held    int
	busy    map[identity.PeerID]int
	waiting map[identity.PeerID][]chan struct{}
	ring    []identity.PeerID // friends with requests waiting
	next    int               // ring position to serve next
}

func newSlots(n int) *slots {
	return &slots{max: max(n, 1), busy: map[identity.PeerID]int{}, waiting: map[identity.PeerID][]chan struct{}{}}
}

// setMax changes the number of slots.
func (s *slots) setMax(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.max = max(n, 1)
	s.grantLocked()
}

// shareLocked is how many slots one friend may hold, given who else wants
// them (p counts even if it holds none yet).
func (s *slots) shareLocked(p identity.PeerID) int {
	k := len(s.busy)
	for q := range s.waiting {
		if _, ok := s.busy[q]; !ok {
			k++
		}
	}
	if _, ok := s.busy[p]; !ok && len(s.waiting[p]) == 0 {
		k++
	}
	return max(1, (s.max+k-1)/k)
}

func (s *slots) takeLocked(p identity.PeerID) {
	s.held++
	s.busy[p]++
}

// acquire waits for a slot for p; false if none came free in time (or ctx
// ended), or too many of p's requests are waiting already.
func (s *slots) acquire(ctx context.Context, p identity.PeerID) bool {
	s.mu.Lock()
	if s.held < s.max && len(s.waiting[p]) == 0 && s.busy[p] < s.shareLocked(p) {
		s.takeLocked(p)
		s.mu.Unlock()
		return true
	}
	if len(s.waiting[p]) >= maxQueued {
		s.mu.Unlock()
		return false
	}
	ch := make(chan struct{})
	if len(s.waiting[p]) == 0 {
		s.ring = append(s.ring, p)
	}
	s.waiting[p] = append(s.waiting[p], ch)
	s.mu.Unlock()

	t := time.NewTimer(queueWait)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-ch:
		return true // granted meanwhile
	default:
	}
	s.dequeueLocked(p, ch)
	return false
}

func (s *slots) dequeueLocked(p identity.PeerID, ch chan struct{}) {
	q := s.waiting[p]
	for i, c := range q {
		if c == ch {
			q = append(q[:i:i], q[i+1:]...)
			break
		}
	}
	if len(q) > 0 {
		s.waiting[p] = q
		return
	}
	delete(s.waiting, p)
	for i, r := range s.ring {
		if r == p {
			s.ring = append(s.ring[:i], s.ring[i+1:]...)
			if s.next > i {
				s.next--
			}
			break
		}
	}
}

// release frees p's slot and hands slots to waiting requests.
func (s *slots) release(p identity.PeerID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held--
	if s.busy[p]--; s.busy[p] <= 0 {
		delete(s.busy, p)
	}
	s.grantLocked()
}

// grantLocked gives free slots to waiting requests, one friend at a time
// round-robin, skipping friends at their share.
func (s *slots) grantLocked() {
	for s.held < s.max && len(s.ring) > 0 {
		granted := false
		for range len(s.ring) {
			if s.next >= len(s.ring) {
				s.next = 0
			}
			p := s.ring[s.next]
			if s.busy[p] >= s.shareLocked(p) {
				s.next++
				continue
			}
			ch := s.waiting[p][0]
			s.takeLocked(p)
			close(ch)
			s.dequeueLocked(p, ch)
			if s.next < len(s.ring) && s.ring[s.next] == p {
				s.next++ // p still waits: serve the next friend first
			}
			granted = true
			break
		}
		if !granted {
			return
		}
	}
}
