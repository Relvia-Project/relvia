// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	// Each source has its own pipeline of chunk requests, sized from its
	// measured speed and round trip: minPipeline to maxPipeline, starting
	// at startPipeline.
	minPipeline   = 2
	maxPipeline   = 32
	startPipeline = 4
	// maxInFlight bounds one download's requests (all sources).
	maxInFlight = 96
	// A request slower than slowFactor times its source's average (and at
	// least slowMin) is also sent to a faster source.
	slowFactor = 3
	slowMin    = 2 * time.Second
	// tickEvery paces speed samples, slow-request checks and the detail
	// snapshot; sources are re-checked every refreshEvery.
	tickEvery    = 250 * time.Millisecond
	refreshEvery = time.Second
	// stallLimit: a run that has nothing to request from anyone for this
	// long goes back to the queue.
	stallLimit = 30 * time.Second
	// swarmMinChunks: smaller files don't ask friends for partial copies.
	swarmMinChunks = 4
	// sourceRetry is how long a source that failed is left alone.
	sourceRetry = 10 * time.Second
	// recentActive: a source counts as active if it delivered this recently.
	recentActive = 3 * time.Second
	// forever avoids a source for the rest of the download.
	forever = 100 * 365 * 24 * time.Hour
	// A rarest-first pick compares at most rarestWindow chunks a source
	// could fetch, and looks at most at rarestScan missing chunks in all,
	// starting after the source's last pick and wrapping around: a pick
	// costs the same for a 200 GiB file as for a small one, and every
	// chunk still comes round.
	rarestWindow = 512
	rarestScan   = 16384
)

// Source states in SourceInfo.
const (
	SourceActive  = "active"  // chunks are coming
	SourceBusy    = "busy"    // it asked us to wait
	SourceIdle    = "idle"    // has nothing we still need
	SourceDropped = "dropped" // not used, see Error
)

// SwarmFeature is announced in Hello by peers that answer HaveQuery and
// serve chunks of files they're still downloading.
const SwarmFeature = "swarm/1"

// SourceInfo is one friend a download gets (or got) chunks from.
type SourceInfo struct {
	Peer        identity.PeerID
	State       string
	Complete    bool  // has the whole file
	Available   int64 // chunks it has
	BytesPerSec float64
	InFlight    int // requests outstanding
	Pipeline    int // requests it may have outstanding
	Chunks      int64
	Bytes       int64
	Strikes     int // damaged chunks received
	Error       string
}

// errNoSources ends a run that no friend can continue; Unwrap gives the
// last source's error, if any.
type noSourcesError struct{ last error }

func (e noSourcesError) Error() string {
	if e.last != nil && !errors.Is(e.last, peer.ErrOffline) {
		return e.last.Error()
	}
	return "no online friend has the rest of the file"
}

func (e noSourcesError) Unwrap() error { return e.last }

type source struct {
	id       identity.PeerID
	complete bool
	bits     bitfield // what a partial source has (nil if complete)
	inflight int
	target   int
	// rate is what it delivers in whole chunks, for planning requests; speed
	// counts bytes as they come, for people.
	rate    float64 // bytes/s, smoothed
	window  int64   // bytes since the last sample
	speed   meter
	avgTime time.Duration
	chunks  int64
	bytes   int64
	strikes int
	lastAt  time.Time
	busy    time.Time // don't ask before
	next    int64     // where its next rarest-first pick starts looking
	dropped bool
	err     string
}

func (s *source) has(i int64) bool { return s.complete || s.bits.has(i) }

func (s *source) count(n int64) int64 {
	if s.complete {
		return n
	}
	return int64(s.bits.count())
}

func (s *source) usable(now time.Time) bool { return !s.dropped && !now.Before(s.busy) }

type chunkReq struct {
	src    *source
	chunk  int64
	start  time.Time
	cancel context.CancelFunc
	got    atomic.Int64 // bytes received so far
}

type result struct {
	req *chunkReq
	n   int
	err error
}

// swarm runs one download from every friend that has (part of) the file.
// Its loop owns the scheduling state; requests run on their own goroutines
// and report back on results.
type swarm struct {
	m       *Manager
	j       *job
	ctx     context.Context
	f       *os.File
	root    []byte
	size    int64
	n       int64
	hashes  []byte
	sources map[identity.PeerID]*source
	// inflight lists each chunk's outstanding requests.
	inflight map[int64][]*chunkReq
	total    int
	missing  []int64 // chunks missing, ascending (had ones go now and then: compact)
	cursor   int     // missing before this are had (all-complete fast path)
	left     int64   // chunks still missing
	results  chan result
	queried  map[identity.PeerID]bool
	lastErr  error
	coming   sync.Once // the first bytes of this run

	refreshedAt time.Time
	sampledAt   time.Time
	stalledAt   time.Time
}

func newSwarm(ctx context.Context, m *Manager, j *job) *swarm {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &swarm{m: m, j: j, ctx: ctx, root: j.rec.RootHash, size: j.rec.Size, n: index.ChunkCount(j.rec.Size),
		sources: map[identity.PeerID]*source{}, inflight: map[int64][]*chunkReq{},
		results: make(chan result, maxInFlight), queried: map[identity.PeerID]bool{}}
}

// start sets the part file and hashes, once known, and finds the chunks
// still missing.
func (s *swarm) start(f *os.File, hashes []byte) {
	m, j := s.m, s.j
	m.mu.Lock()
	defer m.mu.Unlock()
	s.f, s.hashes = f, hashes
	for i := range s.n {
		if !j.have.has(i) {
			s.missing = append(s.missing, i)
		}
	}
	s.left = int64(len(s.missing))
	if j.origin == nil {
		j.origin = make([]byte, s.n)
	}
}

// candidates are the friends that may have the file, with whether they have
// all of it: holders by their file lists, the friend it was added from,
// and friends that said they have part of it.
func (m *Manager) candidates(j *job) map[identity.PeerID]*peerHave {
	out := map[identity.PeerID]*peerHave{}
	for _, p := range j.holders {
		out[p] = &peerHave{complete: true}
	}
	out[j.rec.Source] = &peerHave{complete: true}
	for p, h := range j.avail {
		if h.complete || h.bits.count() > 0 {
			out[p] = h
		} else if _, listed := out[p]; listed && !h.complete {
			// Listed, but says it has nothing (any more): its list is
			// out of date.
			delete(out, p)
		}
	}
	return out
}

// refresh adds friends that came online with the file, drops those gone,
// and asks newly online friends what they have.
func (s *swarm) refresh(now time.Time) {
	s.refreshedAt = now
	m, j := s.m, s.j
	online := map[identity.PeerID]bool{}
	var swarmPeers []identity.PeerID
	for _, p := range m.opts.Peers.Online() {
		if m.opts.Peers.HasFeature(p, Feature) {
			online[p] = true
			if m.opts.Peers.HasFeature(p, SwarmFeature) {
				swarmPeers = append(swarmPeers, p)
			}
		}
	}
	friends := m.friendSet()
	m.mu.Lock()
	stale := now.Sub(j.holdersAt) >= holdersTTL // ListsChanged clears it
	m.mu.Unlock()
	if stale {
		if h, err := m.opts.Store.RemoteHolders(s.ctx, s.root, s.size); err == nil {
			m.mu.Lock()
			j.holders, j.holdersAt = h, now
			m.mu.Unlock()
		}
	}

	m.mu.Lock()
	cands := m.candidates(j)
	avoid := make(map[identity.PeerID]time.Time, len(j.avoid))
	for p, t := range j.avoid {
		avoid[p] = t
	}
	m.mu.Unlock()

	for p, h := range cands {
		if !online[p] || !friends[p] {
			continue
		}
		src := s.sources[p]
		if until := avoid[p]; now.Before(until) {
			continue
		}
		if src == nil {
			src = &source{id: p, target: startPipeline}
			s.sources[p] = src
		} else if src.dropped {
			src.dropped, src.err = false, ""
		}
		src.complete = h.complete
		src.bits = nil
		if !h.complete {
			src.bits = h.bits
		}
	}
	for p, src := range s.sources {
		_, cand := cands[p]
		switch {
		case !friends[p]:
			s.cancelSource(src)
			delete(s.sources, p)
		case !src.dropped && (!online[p] || !cand):
			s.drop(src, 0, "", peer.ErrOffline)
		}
	}

	if s.n >= swarmMinChunks {
		for p := range s.queried {
			if !online[p] {
				delete(s.queried, p)
			}
		}
		for _, p := range swarmPeers {
			if !s.queried[p] && friends[p] {
				s.queried[p] = true
				m.opts.Peers.Send(p, &pb.Envelope{Msg: &pb.Envelope_HaveQuery{
					HaveQuery: &pb.HaveQuery{RootHash: s.root, Size: uint64(s.size)}}})
			}
		}
	}
}

// cancelSource cancels a source's outstanding requests.
func (s *swarm) cancelSource(src *source) {
	for _, reqs := range s.inflight {
		for _, r := range reqs {
			if r.src == src {
				r.cancel()
			}
		}
	}
}

// drop stops using a source, for at least avoidFor.
func (s *swarm) drop(src *source, avoidFor time.Duration, msg string, err error) {
	src.dropped = true
	src.err = msg
	src.rate, src.window = 0, 0
	if err != nil {
		s.lastErr = err
	}
	s.cancelSource(src)
	if avoidFor > 0 {
		s.m.mu.Lock()
		s.j.avoid[src.id] = time.Now().Add(avoidFor)
		s.m.mu.Unlock()
	}
}

// pipeline sizes a source's pipeline to cover its bandwidth-delay
// product, plus two so it never waits between chunks.
func (s *swarm) pipeline(src *source) int {
	if src.rate == 0 {
		return max(src.target, startPipeline)
	}
	rtt := s.m.opts.Peers.RTT(src.id)
	bdp := src.rate * rtt.Seconds() / index.ChunkSize
	return min(max(int(math.Ceil(bdp))+2, minPipeline), maxPipeline)
}

// active lists the sources in use, fastest first.
func (s *swarm) active() []*source {
	out := make([]*source, 0, len(s.sources))
	for _, src := range s.sources {
		if !src.dropped {
			out = append(out, src)
		}
	}
	slices.SortFunc(out, func(a, b *source) int {
		if a.rate != b.rate {
			if a.rate > b.rate {
				return -1
			}
			return 1
		}
		return a.id.Compare(b.id)
	})
	return out
}

func (s *swarm) had(i int64) bool { return s.j.have.has(i) }

// compact drops the chunks we have from s.missing once they're half of it,
// so picks don't step over them again and again.
func (s *swarm) compact() {
	if had := len(s.missing) - int(s.left); had > 0 && had >= len(s.missing)/2 {
		s.missing = slices.DeleteFunc(s.missing, s.had)
		s.cursor = 0
	}
}

// pick chooses a chunk for src: a stuck request's chunk if src is faster,
// otherwise the rarest missing chunk nobody is fetching (lowest first), and
// in the endgame a chunk being fetched elsewhere. -1 if none.
func (s *swarm) pick(src *source, srcs []*source, now time.Time) int64 {
	// Slow-source protection.
	for i, reqs := range s.inflight {
		if len(reqs) != 1 || !src.has(i) {
			continue
		}
		o := reqs[0].src
		// (A source that hasn't delivered yet counts as slow after slowMin.)
		if o == src || src.avgTime == 0 || src.rate <= o.rate {
			continue
		}
		if el := now.Sub(reqs[0].start); el > max(slowFactor*o.avgTime, slowMin) && src.avgTime < el {
			return i
		}
	}

	allComplete := true
	for _, o := range srcs {
		if !o.complete {
			allComplete = false
			break
		}
	}
	if allComplete || s.j.sequential.Load() {
		// Everyone has everything, or the file is wanted in order: lowest
		// first.
		for k := s.cursor; k < len(s.missing); k++ {
			i := s.missing[k]
			if s.had(i) {
				if k == s.cursor {
					s.cursor++
				}
				continue
			}
			if len(s.inflight[i]) == 0 && src.has(i) {
				return i
			}
		}
	} else {
		// Rarest first, among the next rarestWindow chunks src could
		// fetch after its last pick (lowest first among equals).
		best, bestRarity := int64(-1), math.MaxInt
		start, _ := slices.BinarySearch(s.missing, src.next)
		looked, compared := 0, 0
		for ; looked < len(s.missing) && looked < rarestScan && compared < rarestWindow; looked++ {
			i := s.missing[(start+looked)%len(s.missing)]
			if s.had(i) || !src.has(i) || len(s.inflight[i]) > 0 {
				continue
			}
			compared++
			r := 0
			for _, o := range srcs {
				if o.has(i) {
					r++
				}
			}
			if r < bestRarity {
				best, bestRarity = i, r
				if r <= 1 {
					break // only src has it: none rarer
				}
			}
		}
		if best >= 0 {
			src.next = best + 1
			return best
		}
		if looked < len(s.missing) {
			// Nothing in this stretch: carry on from here next time
			// rather than duplicating requests as if all were taken.
			src.next = s.missing[(start+looked)%len(s.missing)]
			return -1
		}
	}

	// Endgame: everything left is requested. When only a few chunks are
	// left, src asks for any it isn't fetching yet. Before that, it takes
	// over (as a second copy) the request it would beat by the most: one
	// expected to finish later than src could deliver it.
	if s.left <= int64(len(srcs)) {
		var pickIdx int64 = -1
		var oldest time.Time
		for i, reqs := range s.inflight {
			if !src.has(i) || slices.ContainsFunc(reqs, func(r *chunkReq) bool { return r.src == src }) {
				continue
			}
			if pickIdx < 0 || reqs[0].start.Before(oldest) {
				pickIdx, oldest = i, reqs[0].start
			}
		}
		return pickIdx
	}
	own := s.chunkTime(src)
	if own == 0 {
		return -1
	}
	var pickIdx int64 = -1
	var gain time.Duration
	for i, reqs := range s.inflight {
		if len(reqs) != 1 || !src.has(i) || reqs[0].src == src {
			continue
		}
		o := reqs[0]
		el := now.Sub(o.start)
		eta := o.src.avgTime - el
		if o.src.avgTime == 0 {
			if el < slowMin {
				continue
			}
			eta = time.Hour // nothing from it yet
		}
		if g := eta - own; g > own/4 && g > gain {
			pickIdx, gain = i, g
		}
	}
	return pickIdx
}

// chunkTime estimates how long src takes to deliver a chunk when idle (0
// if unknown).
func (s *swarm) chunkTime(src *source) time.Duration {
	if src.rate <= 0 {
		return 0
	}
	return time.Duration(float64(index.ChunkSize)/src.rate*float64(time.Second)) + s.m.opts.Peers.RTT(src.id)
}

// assign fills the sources' pipelines.
func (s *swarm) assign(now time.Time) {
	s.compact()
	srcs := s.active()
	for _, src := range srcs {
		if !src.usable(now) {
			continue
		}
		src.target = s.pipeline(src)
		for src.inflight < src.target && s.total < maxInFlight {
			i := s.pick(src, srcs, now)
			if i < 0 {
				break
			}
			s.launch(src, i, now)
		}
	}
}

// launch requests chunk i from src. The request writes the chunk to the
// part file if nobody has yet, then reports on results.
func (s *swarm) launch(src *source, i int64, now time.Time) {
	ctx, cancel := context.WithCancel(s.ctx)
	r := &chunkReq{src: src, chunk: i, start: now, cancel: cancel}
	s.inflight[i] = append(s.inflight[i], r)
	src.inflight++
	s.total++
	m, j := s.m, s.j
	go func() {
		defer cancel()
		bp := m.bufs.Get().(*[]byte)
		defer m.bufs.Put(bp)
		buf := (*bp)[:chunkLen(s.size, i)]
		want := s.hashes[i*index.HashSize : (i+1)*index.HashSize]
		err := fetchChunk(ctx, m.opts.Peers, m.opts.Limits, src.id, s.root, s.size, i, buf, want, func(n int) {
			now := time.Now()
			r.got.Add(int64(n))
			if m.opts.Received != nil {
				m.opts.Received(n)
			}
			src.speed.add(now, int64(n))
			j.speed.add(now, int64(n))
			s.coming.Do(func() { m.dataComing(j) })
		})
		if err == nil {
			m.mu.Lock()
			had := j.have.has(i)
			m.mu.Unlock()
			if !had {
				if _, werr := s.f.WriteAt(buf, i*index.ChunkSize); werr != nil {
					err = localf("writing the part file: %w", werr)
				}
			}
		}
		s.results <- result{req: r, n: len(buf), err: err}
	}()
}

// handle processes a finished request. A non-nil return ends the run.
func (s *swarm) handle(res result, now time.Time) error {
	r, src, i := res.req, res.req.src, res.req.chunk
	reqs := s.inflight[i]
	reqs = slices.DeleteFunc(reqs, func(x *chunkReq) bool { return x == r })
	if len(reqs) == 0 {
		delete(s.inflight, i)
	} else {
		s.inflight[i] = reqs
	}
	src.inflight--
	s.total--
	err := res.err
	var local localError
	switch {
	case err == nil:
		el := now.Sub(r.start)
		if src.avgTime == 0 {
			src.avgTime = el
		} else {
			src.avgTime = (7*src.avgTime + 3*el) / 10
		}
		src.chunks++
		src.bytes += int64(res.n)
		src.window += int64(res.n)
		src.lastAt = now
		s.stalledAt = time.Time{}
		if s.had(i) {
			return nil // a duplicate that lost
		}
		for _, o := range reqs {
			o.cancel()
		}
		s.left--
		s.m.chunkDone(s.j, i, int64(res.n), src.id)
		s.publishReceiving()
	case s.ctx.Err() != nil:
	case errors.Is(err, context.Canceled):
		// A duplicate we cancelled, or a source we dropped.
	case errors.As(err, &local):
		return err
	case errors.Is(err, ErrBadData):
		src.strikes++
		s.m.mu.Lock()
		s.j.strikes[src.id]++
		strikes := s.j.strikes[src.id]
		s.m.mu.Unlock()
		s.m.log.Info("damaged chunk", "id", s.j.rec.ID, "chunk", i, "peer", src.id.Fingerprint())
		if strikes >= maxStrikes {
			s.m.log.Warn("not using a source that sent damaged data", "id", s.j.rec.ID, "peer", src.id.Fingerprint())
			s.drop(src, forever, errBadSource.Error(), errBadSource)
		}
	case errors.Is(err, ErrBusy):
		src.busy = now.Add(time.Duration(500+rand.IntN(1000)) * time.Millisecond)
	case errors.Is(err, ErrMissingChunk):
		if src.bits != nil && src.bits.has(i) {
			src.bits = slices.Clone(src.bits)
			src.bits.clear(i)
		}
	case errors.Is(err, ErrNotFound):
		s.drop(src, 5*time.Minute, err.Error(), err)
	case errors.Is(err, ErrUnavailable):
		s.drop(src, time.Minute, err.Error(), err)
	case errors.Is(err, peer.ErrOffline):
		s.drop(src, 0, "", err)
	default:
		// Connection trouble.
		s.m.log.Info("chunk request failed", "id", s.j.rec.ID, "peer", src.id.Fingerprint(), "err", err)
		s.drop(src, sourceRetry, err.Error(), err)
	}
	return nil
}

// sample updates the sources' speeds.
func (s *swarm) sample(now time.Time) {
	dt := now.Sub(s.sampledAt).Seconds()
	if dt < 1 {
		return
	}
	s.sampledAt = now
	for _, src := range s.sources {
		r := float64(src.window) / dt
		src.window = 0
		if src.rate == 0 {
			src.rate = r
		} else {
			src.rate = 0.6*src.rate + 0.4*r
		}
	}
}

// publish copies the state the API shows into the job.
func (s *swarm) publish(now time.Time) {
	infos := make([]SourceInfo, 0, len(s.sources))
	for _, src := range s.sources {
		in := SourceInfo{Peer: src.id, Complete: src.complete, Available: src.count(s.n), BytesPerSec: src.speed.rate(now),
			InFlight: src.inflight, Pipeline: src.target, Chunks: src.chunks, Bytes: src.bytes,
			Strikes: src.strikes, Error: src.err}
		switch {
		case src.dropped:
			in.State, in.BytesPerSec, in.InFlight = SourceDropped, 0, 0
		case now.Before(src.busy):
			in.State = SourceBusy
		case src.inflight > 0 || now.Sub(src.lastAt) < recentActive:
			in.State = SourceActive
		default:
			in.State = SourceIdle
		}
		infos = append(infos, in)
	}
	slices.SortFunc(infos, func(a, b SourceInfo) int {
		if a.Bytes != b.Bytes {
			if a.Bytes > b.Bytes {
				return -1
			}
			return 1
		}
		return a.Peer.Compare(b.Peer)
	})
	flight := make([]int64, 0, len(s.inflight))
	for i := range s.inflight {
		flight = append(flight, i)
	}
	s.m.mu.Lock()
	s.j.sources, s.j.requested = infos, flight
	s.m.mu.Unlock()
	s.publishReceiving()
}

// publishReceiving adds up what has arrived of the chunks being fetched. Of
// a chunk fetched twice, only the copy that is further along counts.
func (s *swarm) publishReceiving() {
	var sum int64
	for _, reqs := range s.inflight {
		var most int64
		for _, r := range reqs {
			most = max(most, r.got.Load())
		}
		sum += most
	}
	s.m.mu.Lock()
	s.j.receiving = sum
	s.m.mu.Unlock()
}

// fetchHashes gets the chunk hashes from the first source that has them.
func (s *swarm) fetchHashes() ([]byte, error) {
	for _, src := range s.active() {
		var hashes []byte
		err := retryBusy(s.ctx, func() error {
			var err error
			hashes, err = fetchHashes(s.ctx, s.m.opts.Peers, src.id, s.root, s.size)
			return err
		})
		if err == nil {
			return hashes, nil
		}
		if s.ctx.Err() != nil {
			return nil, s.ctx.Err()
		}
		switch {
		case errors.Is(err, ErrBadData):
			s.drop(src, forever, "sent a damaged chunk list", err)
		case errors.Is(err, ErrNotFound):
			s.drop(src, 5*time.Minute, err.Error(), err)
		case errors.Is(err, ErrUnavailable):
			s.drop(src, time.Minute, err.Error(), err)
		default:
			s.drop(src, sourceRetry, err.Error(), err)
		}
	}
	return nil, noSourcesError{s.lastErr}
}

// run downloads the missing chunks, until done, stopped or stuck.
func (s *swarm) run() (err error) {
	defer s.finish()
	now := time.Now()
	s.sampledAt = now
	s.refresh(now)
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	save := time.NewTicker(saveEvery)
	defer save.Stop()
	for {
		if s.left == 0 {
			return nil
		}
		now = time.Now()
		s.assign(now)
		if s.total == 0 {
			if len(s.active()) == 0 {
				return noSourcesError{s.lastErr}
			}
			if s.stalledAt.IsZero() {
				s.stalledAt = now
			} else if now.Sub(s.stalledAt) > stallLimit {
				return noSourcesError{}
			}
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case res := <-s.results:
			if err := s.handle(res, time.Now()); err != nil {
				return err
			}
		case <-s.j.wake:
			s.refresh(time.Now())
		case now := <-t.C:
			s.sample(now)
			if now.Sub(s.refreshedAt) >= refreshEvery {
				s.refresh(now)
			}
			s.publish(now)
		case <-save.C:
			if err := s.m.save(s.j, s.f); err != nil {
				return err
			}
		}
	}
}

// finish cancels outstanding requests and waits for them, and stops the
// friends' availability updates.
func (s *swarm) finish() {
	for _, reqs := range s.inflight {
		for _, r := range reqs {
			r.cancel()
		}
	}
	for s.total > 0 {
		res := <-s.results
		s.handle(res, time.Now())
	}
	for p := range s.queried {
		s.m.opts.Peers.Send(p, &pb.Envelope{Msg: &pb.Envelope_HaveCancel{
			HaveCancel: &pb.HaveCancel{RootHash: s.root, Size: uint64(s.size)}}})
	}
	s.m.mu.Lock()
	s.j.sources, s.j.requested, s.j.receiving = nil, nil, 0
	s.m.mu.Unlock()
}
