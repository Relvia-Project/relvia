// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"errors"
	"slices"

	"golang.org/x/time/rate"

	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
	"git.drakia.xyz/Relvia/slop/daemon/internal/index"
	"git.drakia.xyz/Relvia/slop/daemon/internal/peer"
	"git.drakia.xyz/Relvia/slop/daemon/proto"
)

// maxSubscriptions bounds the files one friend may follow with HaveQuery.
const maxSubscriptions = 4096

// HaveQuerys a friend may send: each reads the database (and stats files),
// so more are dropped. We send one per friend per big running download.
const (
	haveQueryRate  = 20 // per second
	haveQueryBurst = 64
)

// peerHave is what a friend told us they have of a file.
type peerHave struct {
	complete bool
	bits     bitfield
}

func (h *peerHave) clone() *peerHave {
	return &peerHave{complete: h.complete, bits: slices.Clone(h.bits)}
}

// fromBits copies a received bitfield for a file of n chunks, ignoring
// bits past the end.
func fromBits(b []byte, n int64) bitfield {
	out := newBitfield(n)
	copy(out, b)
	if r := n % 8; r != 0 && len(out) > 0 {
		out[len(out)-1] &= byte(1<<r) - 1
	}
	return out
}

func contentKey(root []byte, size int64) (ContentKey, bool) {
	var k ContentKey
	if len(root) != index.HashSize || size < 0 {
		return k, false
	}
	copy(k.Hash[:], root)
	k.Size = size
	return k, true
}

func (j *job) key() ContentKey {
	k, _ := contentKey(j.rec.RootHash, j.rec.Size)
	return k
}

// HandleMessage handles availability messages from the control stream,
// and reports whether it was one.
func (m *Manager) HandleMessage(p identity.PeerID, env *pb.Envelope) bool {
	switch msg := env.Msg.(type) {
	case *pb.Envelope_HaveQuery:
		q := msg.HaveQuery
		if k, ok := contentKey(q.RootHash, int64(q.Size)); ok && m.allowHaveQuery(p) {
			// Looking it up reads the database: not on the reader.
			go m.haveQuery(p, k)
		}
	case *pb.Envelope_HaveCancel:
		if k, ok := contentKey(msg.HaveCancel.RootHash, int64(msg.HaveCancel.Size)); ok {
			m.mu.Lock()
			m.unsubscribeLocked(p, k)
			m.mu.Unlock()
		}
	case *pb.Envelope_HaveMap:
		h := msg.HaveMap
		if k, ok := contentKey(h.RootHash, int64(h.Size)); ok {
			m.haveReceived(p, k, func(old *peerHave, n int64) *peerHave {
				return &peerHave{complete: h.Complete, bits: fromBits(h.Bitfield, n)}
			})
		}
	case *pb.Envelope_HaveUpdate:
		u := msg.HaveUpdate
		if k, ok := contentKey(u.RootHash, int64(u.Size)); ok {
			m.haveReceived(p, k, func(old *peerHave, n int64) *peerHave {
				h := &peerHave{bits: newBitfield(n)}
				if old != nil {
					h = old.clone()
				}
				for _, i := range u.Chunks {
					// Compare unsigned: an index >= 2^63 is negative as an int64.
					if i < uint64(n) {
						h.bits.set(int64(i))
					}
				}
				h.complete = h.complete || u.Complete
				return h
			})
		}
	default:
		return false
	}
	return true
}

// haveReceived updates what a friend has of a file we're downloading, and
// lets running downloads of it know.
func (m *Manager) haveReceived(p identity.PeerID, k ContentKey, update func(old *peerHave, n int64) *peerHave) {
	m.mu.Lock()
	defer m.mu.Unlock()
	started := false
	for _, j := range m.jobs {
		if j.rec.State == StateCompleted || j.key() != k {
			continue
		}
		if j.avail == nil {
			j.avail = map[identity.PeerID]*peerHave{}
		}
		j.avail[p] = update(j.avail[p], index.ChunkCount(k.Size))
		if j.running() {
			select {
			case j.wake <- struct{}{}:
			default:
			}
		} else {
			started = true
		}
	}
	if started {
		m.Schedule()
	}
}

// allowHaveQuery reports whether a friend's HaveQuery is within their
// rate limit.
func (m *Manager) allowHaveQuery(p identity.PeerID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.haveLimits[p]
	if l == nil {
		l = rate.NewLimiter(haveQueryRate, haveQueryBurst)
		m.haveLimits[p] = l
	}
	return l.Allow()
}

// haveQuery answers a friend's HaveQuery and subscribes them to updates.
func (m *Manager) haveQuery(p identity.PeerID, k ContentKey) {
	m.mu.Lock()
	if m.subs[k] == nil {
		m.subs[k] = map[identity.PeerID]bool{}
	}
	if !m.subs[k][p] && m.subCount[p] < maxSubscriptions {
		m.subs[k][p] = true
		m.subCount[p]++
	}
	m.mu.Unlock()
	m.send(p, m.haveMap(p, k))
}

func (m *Manager) unsubscribeLocked(p identity.PeerID, k ContentKey) {
	if m.subs[k][p] {
		delete(m.subs[k], p)
		m.subCount[p]--
		if len(m.subs[k]) == 0 {
			delete(m.subs, k)
		}
	}
}

// PeerGone forgets a friend that disconnected: their subscriptions and
// what they said they have.
func (m *Manager) PeerGone(p identity.PeerID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.subs {
		m.unsubscribeLocked(p, k)
	}
	delete(m.subCount, p)
	delete(m.haveLimits, p)
	for _, j := range m.jobs {
		delete(j.avail, p)
	}
}

// Prune forgets friends that were removed.
func (m *Manager) Prune(friends []identity.PeerID) {
	m.mu.Lock()
	var gone []identity.PeerID
	for p := range m.subCount {
		if !slices.Contains(friends, p) {
			gone = append(gone, p)
		}
	}
	for p := range m.haveLimits {
		if !slices.Contains(friends, p) && !slices.Contains(gone, p) {
			gone = append(gone, p)
		}
	}
	for _, j := range m.jobs {
		for p := range j.avail {
			if !slices.Contains(friends, p) && !slices.Contains(gone, p) {
				gone = append(gone, p)
			}
		}
	}
	m.mu.Unlock()
	for _, p := range gone {
		m.PeerGone(p)
		if m.opts.Limits != nil {
			m.opts.Limits.Forget(p)
		}
	}
}

// partialJob finds an unfinished download of some content with chunks the
// friend may get from us: one whose target folder they can see.
func (m *Manager) partialJob(p identity.PeerID, k ContentKey) *job {
	if m.opts.PartialVisible == nil {
		return nil
	}
	type cand struct {
		j   *job
		dir string
	}
	var cands []cand
	m.mu.Lock()
	for _, id := range m.order {
		j := m.jobs[id]
		if j.rec.State != StateCompleted && j.have != nil && j.rec.HasHashes && j.key() == k {
			cands = append(cands, cand{j, j.rec.Dir})
		}
	}
	m.mu.Unlock()
	for _, c := range cands {
		if m.opts.PartialVisible(p, c.dir) {
			return c.j
		}
	}
	return nil
}

// haveMap is what we have of some content, as the friend may see it.
func (m *Manager) haveMap(p identity.PeerID, k ContentKey) *pb.Envelope {
	hm := &pb.HaveMap{RootHash: k.Hash[:], Size: uint64(k.Size)}
	if m.opts.HasComplete != nil && m.opts.HasComplete(p, k.Hash[:], k.Size) {
		hm.Complete = true
	} else if j := m.partialJob(p, k); j != nil {
		m.mu.Lock()
		if j.have != nil {
			hm.Bitfield = slices.Clone(j.have)
		}
		m.mu.Unlock()
	}
	return &pb.Envelope{Msg: &pb.Envelope_HaveMap{HaveMap: hm}}
}

// send sends on a friend's control stream; a friend that's gone is
// forgotten.
func (m *Manager) send(p identity.PeerID, env *pb.Envelope) {
	if err := m.opts.Peers.Send(p, env); errors.Is(err, peer.ErrOffline) {
		m.PeerGone(p)
	}
}

// Partial serves chunks of unfinished downloads (see UploaderOptions).
func (m *Manager) Partial(p identity.PeerID, root []byte, size int64) (PartialFile, bool) {
	k, ok := contentKey(root, size)
	if !ok {
		return PartialFile{}, false
	}
	j := m.partialJob(p, k)
	if j == nil {
		return PartialFile{}, false
	}
	m.mu.Lock()
	hashes, id, name, part := j.hashes, j.rec.ID, j.rec.Name, j.rec.PartPath
	m.mu.Unlock()
	if hashes == nil {
		h, err := m.opts.Store.DownloadHashes(m.ctx, id)
		if err != nil || h == nil {
			return PartialFile{}, false
		}
		hashes = h
	}
	return PartialFile{Name: name, Path: part, Hashes: hashes, Has: func(i int64) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return j.have != nil && j.have.has(i)
	}}, true
}

// flushHave sends the chunks downloads got since the last flush to the
// friends following them.
func (m *Manager) flushHave() {
	type update struct {
		k      ContentKey
		chunks []uint64
		dir    string
		subs   []identity.PeerID
	}
	var ups []update
	m.mu.Lock()
	for k, chunks := range m.pending {
		u := update{k: k, chunks: chunks}
		for p := range m.subs[k] {
			u.subs = append(u.subs, p)
		}
		for _, j := range m.jobs {
			if j.key() == k && j.rec.State != StateCompleted {
				u.dir = j.rec.Dir
				break
			}
		}
		if len(u.subs) > 0 && u.dir != "" {
			ups = append(ups, u)
		}
	}
	clear(m.pending)
	m.mu.Unlock()
	if m.opts.PartialVisible == nil {
		return
	}
	for _, u := range ups {
		for _, p := range u.subs {
			if m.opts.PartialVisible(p, u.dir) {
				m.send(p, &pb.Envelope{Msg: &pb.Envelope_HaveUpdate{HaveUpdate: &pb.HaveUpdate{
					RootHash: u.k.Hash[:], Size: uint64(u.k.Size), Chunks: u.chunks}}})
			}
		}
	}
}

// availabilityChanged tells the friends following some content that our
// copy is complete now, or gone: what they get is a fresh HaveMap or a
// HaveUpdate saying complete.
func (m *Manager) availabilityChanged(k ContentKey) {
	m.flushHave()
	m.mu.Lock()
	var subs []identity.PeerID
	for p := range m.subs[k] {
		subs = append(subs, p)
	}
	m.mu.Unlock()
	for _, p := range subs {
		env := m.haveMap(p, k)
		if hm := env.GetHaveMap(); hm.Complete {
			env = &pb.Envelope{Msg: &pb.Envelope_HaveUpdate{HaveUpdate: &pb.HaveUpdate{
				RootHash: hm.RootHash, Size: hm.Size, Complete: true}}}
		}
		m.send(p, env)
	}
}
