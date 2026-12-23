// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeebo/blake3"
	"golang.org/x/time/rate"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/peer"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

const (
	// DefaultMaxActive is how many downloads run at once unless set.
	DefaultMaxActive = 3
	// saveEvery is how often a running download's progress is saved.
	saveEvery = 5 * time.Second
	// scheduleEvery re-checks queued downloads for sources even without an
	// event.
	scheduleEvery = 10 * time.Second
	// holdersTTL is how long the friends holding a file are cached.
	holdersTTL = time.Minute
	// maxStrikes bad chunks from one friend stop using them for a file.
	maxStrikes = 3
	// diskMargin is left free on the download volume.
	diskMargin = 64 << 20
	retryMin   = 2 * time.Second
	retryMax   = time.Minute
	// IncompleteDir holds part files, inside the download folder (or the
	// chosen folder of a download elsewhere). Dot folders aren't indexed.
	IncompleteDir = ".relvia-incomplete"
)

// States reported for downloads; store states plus "active".
const (
	StateQueued    = store.DownloadQueued
	StateActive    = "active"
	StatePaused    = store.DownloadPaused
	StateCompleted = store.DownloadCompleted
	StateFailed    = store.DownloadFailed
)

// Detail of a queued or active download.
const (
	StatusWaiting     = "waiting"     // queued, no friend with the file is online
	StatusConnecting  = "connecting"  // fetching the chunk list
	StatusChecking    = "checking"    // verifying an existing part file
	StatusDownloading = "downloading" // receiving chunks
	StatusFinishing   = "finishing"   // moving the file into place
)

// ManagerOptions configure a Manager.
type ManagerOptions struct {
	Log   *slog.Logger
	Store *store.Store
	Peers Peers
	// Friends returns the current friends.
	Friends func() []identity.PeerID
	// MaxActive is how many downloads run at once (default 3).
	MaxActive int
	// Completed is called once a file is in place (to add it to our index
	// without reading it again).
	Completed func(path string, size int64, root, chunks []byte)
	// Changed is called when downloads changed state (ids), or when the
	// list itself changed: added, removed or reordered (list).
	Changed func(ids []int64, list bool)
	// Limits are the speed limits (nil: none).
	Limits *Limits
	// Received, if set, is told of file data as it arrives (whether or not
	// it turns out to be needed). It must not block.
	Received func(n int)
	// HasComplete reports whether a friend can download a complete copy of
	// some content from us (to answer their HaveQuery).
	HasComplete func(p identity.PeerID, root []byte, size int64) bool
	// PartialVisible reports whether a friend may get chunks of an
	// unfinished download going to dir from us (nil: nobody may).
	PartialVisible func(p identity.PeerID, dir string) bool
}

// Request is a file to download.
type Request struct {
	RootHash []byte
	Size     int64
	Name     string // as the friend names it
	RelDir   string // within a folder download
	Dir      string // absolute folder to put it in
	PartDir  string // absolute folder to assemble it in
	Source   identity.PeerID
	// Sequential fetches the file in order (see store.Download).
	Sequential bool
}

// Info is a download as the API shows it.
type Info struct {
	store.Download
	Status      string          // detail of queued and active downloads
	Current     identity.PeerID // the fastest friend it's coming from now (zero if none)
	Sources     int             // friends it's coming from now
	BytesPerSec float64
	Chunks      int64
	ChunksDone  int64
	// Receiving is how much has arrived of chunks that aren't complete (and
	// so not in DoneBytes) yet.
	Receiving int64
}

// Left is how many bytes are still to come.
func (in Info) Left() int64 { return max(in.Size-in.DoneBytes-in.Receiving, 0) }

// Manager queues and runs downloads.
type Manager struct {
	opts   ManagerOptions
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	wake   chan struct{}
	// wakeTimer re-runs schedule at wakeAt, when the earliest backoff
	// ends. Only the loop goroutine (and Stop, after it) uses them.
	wakeTimer *time.Timer
	wakeAt    time.Time
	bufs      sync.Pool
	moveMu    sync.Mutex // picking final names
	addMu     sync.Mutex // picking part paths: held for all of Add

	mu        sync.Mutex
	jobs      map[int64]*job
	byKey     map[ContentKey][]*job // jobs by content (completed ones too)
	order     []int64               // queue order
	running   map[int64]*job        // jobs with a run going (start to ended)
	groups    map[int64]store.DownloadGroup
	maxActive int

	// Availability: who follows which of our files (HaveQuery), and the
	// chunks got since the last flush.
	subs     map[ContentKey]map[identity.PeerID]bool
	subCount map[identity.PeerID]int
	pending  map[ContentKey][]uint64
	// haveLimits rate-limits each friend's HaveQuerys.
	haveLimits map[identity.PeerID]*rate.Limiter
}

type job struct {
	rec    store.Download
	have   bitfield // nil until known
	hashes []byte   // loaded when running
	status string
	speed  meter // of this run
	// While running: the sources, the chunks requested and how much of those
	// has arrived, as last published by the swarm.
	sources   []SourceInfo
	requested []int64
	receiving int64
	wake      chan struct{} // new availability for a running download
	// origin says which friend each chunk came from: originPeers[v-1], 0
	// if unknown (from an earlier run of the daemon).
	origin      []byte
	originPeers []identity.PeerID

	cancel   context.CancelFunc // set while running
	done     chan struct{}
	stopped  bool // a pause, cancel or shutdown ended the run
	removing bool // being cancelled: never start again

	avoid     map[identity.PeerID]time.Time // friends not to use until
	strikes   map[identity.PeerID]int
	notBefore time.Time
	backoff   time.Duration
	holders   []identity.PeerID
	holdersAt time.Time
	avail     map[identity.PeerID]*peerHave // what friends said they have
	// sequential mirrors rec.Sequential for the swarm, which reads it
	// without m.mu.
	sequential atomic.Bool
}

func newJob(d store.Download) *job {
	j := &job{rec: d, avoid: map[identity.PeerID]time.Time{}, strikes: map[identity.PeerID]int{},
		wake: make(chan struct{}, 1)}
	j.sequential.Store(d.Sequential)
	return j
}

func (j *job) running() bool { return j.cancel != nil }

// NewManager creates a manager; call Start to load saved downloads.
func NewManager(ctx context.Context, opts ManagerOptions) *Manager {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.MaxActive <= 0 {
		opts.MaxActive = DefaultMaxActive
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &Manager{opts: opts, log: opts.Log, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1),
		jobs: map[int64]*job{}, byKey: map[ContentKey][]*job{}, running: map[int64]*job{}, groups: map[int64]store.DownloadGroup{}, maxActive: opts.MaxActive,
		subs: map[ContentKey]map[identity.PeerID]bool{}, subCount: map[identity.PeerID]int{},
		pending: map[ContentKey][]uint64{}, haveLimits: map[identity.PeerID]*rate.Limiter{}}
	m.bufs.New = func() any { b := make([]byte, index.ChunkSize); return &b }
	return m
}

// Start loads saved downloads and starts the queue.
func (m *Manager) Start() error {
	dls, err := m.opts.Store.Downloads(m.ctx)
	if err != nil {
		return err
	}
	groups, err := m.opts.Store.DownloadGroups(m.ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	for _, d := range dls {
		j := newJob(d)
		if d.Have != nil {
			j.have = bitfield(d.Have)
		}
		j.rec.Have = nil
		m.addJobLocked(j)
	}
	for _, g := range groups {
		m.groups[g.ID] = g
	}
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.loop()
	}()
	m.Schedule()
	return nil
}

// Stop ends running downloads, saving their progress.
func (m *Manager) Stop() {
	m.mu.Lock()
	for _, j := range m.jobs {
		if j.running() {
			j.stopped = true
		}
	}
	m.mu.Unlock()
	m.cancel()
	m.wg.Wait()
	if m.wakeTimer != nil {
		m.wakeTimer.Stop()
	}
}

// Schedule re-checks the queue soon: call it when friends connect or their
// lists change.
func (m *Manager) Schedule() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// ListsChanged forgets cached sources, since friends' lists changed.
func (m *Manager) ListsChanged() {
	m.mu.Lock()
	for _, j := range m.jobs {
		j.holdersAt = time.Time{}
	}
	m.mu.Unlock()
	m.Schedule()
}

// SetMaxActive changes how many downloads run at once.
func (m *Manager) SetMaxActive(n int) {
	m.mu.Lock()
	m.maxActive = max(n, 1)
	m.mu.Unlock()
	m.Schedule()
}

func (m *Manager) changed(ids []int64, list bool) {
	if m.opts.Changed != nil && (len(ids) > 0 || list) {
		m.opts.Changed(ids, list)
	}
}

func (m *Manager) loop() {
	t := time.NewTicker(scheduleEvery)
	defer t.Stop()
	have := time.NewTicker(500 * time.Millisecond)
	defer have.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.wake:
			m.schedule()
		case <-t.C:
			m.schedule()
		case <-have.C:
			m.flushHave()
		}
	}
}

// --- Adding and listing ----------------------------------------------------

// Add queues downloads, as a folder download if group is non-nil. It
// returns the new downloads.
func (m *Manager) Add(ctx context.Context, group *store.DownloadGroup, reqs []Request) ([]store.Download, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	// Two Adds of the same content must not pick the same part path
	// between reading the taken ones and inserting theirs.
	m.addMu.Lock()
	defer m.addMu.Unlock()
	now := time.Now()
	dls := make([]store.Download, len(reqs))
	m.mu.Lock()
	taken := map[string]bool{}
	next := map[string]int{} // part path base -> next number to try
	for _, j := range m.jobs {
		if j.rec.State != StateCompleted {
			taken[j.rec.PartPath] = true
		}
	}
	m.mu.Unlock()
	for i, r := range reqs {
		if len(r.RootHash) != index.HashSize || r.Size < 0 {
			return nil, errors.New("invalid file hash or size")
		}
		if r.Size > index.MaxFileSize {
			return nil, ErrTooLarge
		}
		// Part files are named by content, so a download cancelled with
		// its part file kept picks up where it left off when added again.
		base := filepath.Join(r.PartDir, hex.EncodeToString(r.RootHash))
		part := base + ".part"
		// next[base] skips the numbers already tried: a folder of many
		// identical files (empty ones, say) would otherwise retry them all
		// for each file.
		for n := max(next[base], 2); taken[part]; n++ {
			part = base + "-" + strconv.Itoa(n) + ".part"
			next[base] = n + 1
		}
		taken[part] = true
		dls[i] = store.Download{RootHash: r.RootHash, Size: r.Size, Name: r.Name, RelDir: r.RelDir, Dir: r.Dir,
			PartPath: part, Source: r.Source, State: StateQueued, Sequential: r.Sequential, AddedAt: now}
	}
	if err := m.opts.Store.AddDownloads(ctx, group, dls); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if group != nil {
		m.groups[group.ID] = *group
	}
	for _, d := range dls {
		m.addJobLocked(newJob(d))
	}
	m.mu.Unlock()
	m.changed(nil, true)
	m.Schedule()
	return dls, nil
}

func (m *Manager) infoLocked(j *job) Info {
	in := Info{Download: j.rec, Status: j.status, Receiving: j.receiving, Chunks: index.ChunkCount(j.rec.Size)}
	best := -1.0
	for _, src := range j.sources {
		if src.State == SourceActive {
			in.Sources++
			if src.BytesPerSec > best {
				in.Current, best = src.Peer, src.BytesPerSec
			}
		}
	}
	in.Have = nil
	switch {
	case j.rec.State == StateCompleted:
		in.ChunksDone = in.Chunks
	case j.have != nil:
		in.ChunksDone = int64(j.have.count())
	}
	// A run takes a moment to end after its download completed or was
	// paused, which then isn't active any more.
	if j.running() && j.rec.State == StateQueued {
		in.State = StateActive
		in.BytesPerSec = j.speed.rate(time.Now())
	} else {
		in.Current = identity.PeerID{}
	}
	return in
}

// List returns every download in queue order.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.infoLocked(m.jobs[id]))
	}
	return out
}

// Active returns the downloads being fetched, by ID. Unlike List, it
// costs only as much as the few running downloads.
func (m *Manager) Active() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.running))
	for id, j := range m.running {
		if m.jobs[id] != j || j.rec.State != StateQueued {
			continue
		}
		out = append(out, m.infoLocked(j))
	}
	slices.SortFunc(out, func(a, b Info) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Get returns one download.
func (m *Manager) Get(id int64) (Info, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Info{}, false
	}
	return m.infoLocked(j), true
}

// Chunk map cells (Detail.Map).
const (
	CellMissing   = 0
	CellRequested = 1 // being fetched
	CellPartly    = 2 // some of the cell's chunks are done
	CellDone      = 3 // done, from an unknown friend (an earlier run)
	// CellFrom+k: done, from Detail.Peers[k].
	CellFrom = 4
)

// MaxCells is the most chunk map cells Detail returns.
const MaxCells = 4096

// Detail is a download with its sources and a chunk map.
type Detail struct {
	Info
	Sources []SourceInfo
	// Map has one cell per chunk, or per run of chunks when there are more
	// than the cells asked for.
	Map   []byte
	Peers []identity.PeerID // for CellFrom cells
}

// Detail returns a download with its sources and a chunk map of at most
// cells cells.
func (m *Manager) Detail(id int64, cells int) (Detail, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Detail{}, false
	}
	d := Detail{Info: m.infoLocked(j), Sources: slices.Clone(j.sources), Peers: slices.Clone(j.originPeers)}
	n := index.ChunkCount(j.rec.Size)
	cells = min(max(cells, 1), MaxCells)
	if n == 0 {
		return d, true
	}
	cells = int(min(int64(cells), n))
	requested := make(map[int64]bool, len(j.requested))
	for _, i := range j.requested {
		requested[i] = true
	}
	d.Map = make([]byte, cells)
	done := j.rec.State == StateCompleted
	for c := range cells {
		lo, hi := int64(c)*n/int64(cells), int64(c+1)*n/int64(cells)
		var had, req int64
		var from [256]int64
		for i := lo; i < hi; i++ {
			switch {
			case done || j.have.has(i):
				had++
				if j.origin != nil {
					from[j.origin[i]]++
				}
			case requested[i]:
				req++
			}
		}
		switch {
		case had == hi-lo:
			d.Map[c] = CellDone
			best := int64(0)
			for k := 1; k < len(from); k++ {
				if from[k] > best {
					best, d.Map[c] = from[k], byte(CellFrom+k-1)
				}
			}
		case req > 0:
			d.Map[c] = CellRequested
		case had > 0:
			d.Map[c] = CellPartly
		}
	}
	return d, true
}

// Groups returns the folder downloads.
func (m *Manager) Groups() map[int64]store.DownloadGroup {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]store.DownloadGroup, len(m.groups))
	for k, v := range m.groups {
		out[k] = v
	}
	return out
}

// GroupMembers returns the downloads of folder downloads.
func (m *Manager) GroupMembers(groups []int64) []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []int64
	for _, id := range m.order {
		if slices.Contains(groups, m.jobs[id].rec.GroupID) {
			out = append(out, id)
		}
	}
	return out
}

// ContentKey identifies content.
type ContentKey = store.ContentKey

// addJobLocked adds a job at the end of the queue.
func (m *Manager) addJobLocked(j *job) {
	m.jobs[j.rec.ID] = j
	m.order = append(m.order, j.rec.ID)
	k := j.key()
	m.byKey[k] = append(m.byKey[k], j)
}

// dropJobLocked forgets a job; the caller takes it out of m.order.
func (m *Manager) dropJobLocked(j *job) {
	delete(m.jobs, j.rec.ID)
	k := j.key()
	if js := slices.DeleteFunc(m.byKey[k], func(o *job) bool { return o == j }); len(js) > 0 {
		m.byKey[k] = js
	} else {
		delete(m.byKey, k)
	}
}

// withKeyLocked returns the downloads of some content, in queue order.
// Friends ask about content all the time (HaveMap, HaveQuery, chunks of
// partial files): this is a map lookup, not a walk of every download.
func (m *Manager) withKeyLocked(k ContentKey) []*job {
	js := m.byKey[k]
	if len(js) > 1 {
		js = slices.Clone(js)
		slices.SortFunc(js, func(a, b *job) int { return cmp.Compare(a.rec.Position, b.rec.Position) })
	}
	return js
}

// Unfinished finds downloads not completed yet for some contents: so
// files being downloaded can be marked in listings.
func (m *Manager) Unfinished(keys []ContentKey) map[ContentKey]Info {
	want := make(map[ContentKey]bool, len(keys))
	for _, k := range keys {
		want[k] = true
	}
	out := map[ContentKey]Info{}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range want {
		for _, j := range m.withKeyLocked(k) {
			if j.rec.State != StateCompleted {
				out[k] = m.infoLocked(j) // the first in the queue
				break
			}
		}
	}
	return out
}

// UnfinishedOf lists every unfinished download of some content, in queue
// order.
func (m *Manager) UnfinishedOf(k ContentKey) []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Info
	for _, j := range m.withKeyLocked(k) {
		if j.rec.State != StateCompleted {
			out = append(out, m.infoLocked(j))
		}
	}
	return out
}

// --- Control ---------------------------------------------------------------

// ErrUnknown is returned for an ID that isn't a download.
var ErrUnknown = errors.New("no such download")

// stopLocked ends a running download and returns a channel closed once it
// has stopped (nil if it wasn't running).
func (m *Manager) stopLocked(j *job) chan struct{} {
	if !j.running() {
		return nil
	}
	j.stopped = true
	j.cancel()
	return j.done
}

func wait(chans []chan struct{}) {
	for _, c := range chans {
		if c != nil {
			<-c
		}
	}
}

func (m *Manager) setStateLocked(state, msg string, jobs ...*job) {
	ids := make([]int64, len(jobs))
	for i, j := range jobs {
		j.rec.State, j.rec.Error = state, msg
		ids[i] = j.rec.ID
	}
	if err := m.opts.Store.SetDownloadState(context.WithoutCancel(m.ctx), ids, state, msg); err != nil {
		m.log.Warn("save download state", "downloads", len(ids), "err", err)
	}
}

// jobsLocked returns the downloads with these IDs, or ErrUnknown if one
// doesn't exist.
func (m *Manager) jobsLocked(ids []int64) ([]*job, error) {
	jobs := make([]*job, len(ids))
	for i, id := range ids {
		j, ok := m.jobs[id]
		if !ok {
			return nil, ErrUnknown
		}
		jobs[i] = j
	}
	return jobs, nil
}

// Pause stops downloads (queued or running) until resumed.
func (m *Manager) Pause(ids []int64) error {
	var waits []chan struct{}
	var changed []int64
	m.mu.Lock()
	jobs, err := m.jobsLocked(ids)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	jobs = slices.DeleteFunc(jobs, func(j *job) bool { return j.rec.State != StateQueued })
	m.setStateLocked(StatePaused, "", jobs...)
	for _, j := range jobs {
		j.status = ""
		waits = append(waits, m.stopLocked(j))
		changed = append(changed, j.rec.ID)
	}
	m.mu.Unlock()
	wait(waits)
	m.changed(changed, false)
	m.Schedule()
	return nil
}

// SetSequential switches in-order fetching on or off. A running download
// changes how it picks its next chunks at once.
func (m *Manager) SetSequential(ids []int64, on bool) error {
	m.mu.Lock()
	jobs, err := m.jobsLocked(ids)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	jobs = slices.DeleteFunc(jobs, func(j *job) bool {
		return j.rec.Sequential == on || j.rec.State == StateCompleted
	})
	changed := make([]int64, len(jobs))
	for i, j := range jobs {
		changed[i] = j.rec.ID
	}
	if err := m.opts.Store.SetDownloadSequential(m.ctx, changed, on); err != nil {
		m.mu.Unlock()
		return err
	}
	for _, j := range jobs {
		j.rec.Sequential = on
		j.sequential.Store(on)
		select {
		case j.wake <- struct{}{}:
		default:
		}
	}
	m.mu.Unlock()
	m.changed(changed, false)
	return nil
}

// Resume queues paused (or failed) downloads again.
func (m *Manager) Resume(ids []int64) error {
	var changed []int64
	m.mu.Lock()
	jobs, err := m.jobsLocked(ids)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	jobs = slices.DeleteFunc(jobs, func(j *job) bool {
		return j.rec.State != StatePaused && j.rec.State != StateFailed
	})
	m.setStateLocked(StateQueued, "", jobs...)
	for _, j := range jobs {
		j.notBefore, j.backoff = time.Time{}, 0
		clear(j.avoid)
		clear(j.strikes)
		changed = append(changed, j.rec.ID)
	}
	m.mu.Unlock()
	m.changed(changed, false)
	m.Schedule()
	return nil
}

// Cancel removes downloads from the list. Unfinished ones are stopped and
// their part files deleted, unless keepPartial; completed files are never
// touched.
func (m *Manager) Cancel(ids []int64, keepPartial bool) error {
	var waits []chan struct{}
	var gone []*job
	m.mu.Lock()
	for _, id := range ids {
		j, ok := m.jobs[id]
		if !ok {
			m.mu.Unlock()
			return ErrUnknown
		}
		j.removing = true
		waits = append(waits, m.stopLocked(j))
		gone = append(gone, j)
	}
	m.mu.Unlock()
	wait(waits)
	if err := m.remove(gone, keepPartial); err != nil {
		return err
	}
	m.Schedule()
	return nil
}

// Clear removes completed (and failed) downloads from the list.
func (m *Manager) Clear() error {
	var gone []*job
	m.mu.Lock()
	for _, id := range m.order {
		if j := m.jobs[id]; j.rec.State == StateCompleted || j.rec.State == StateFailed {
			gone = append(gone, j)
		}
	}
	m.mu.Unlock()
	return m.remove(gone, false)
}

func (m *Manager) remove(gone []*job, keepPartial bool) error {
	if len(gone) == 0 {
		return nil
	}
	ids := make([]int64, len(gone))
	for i, j := range gone {
		ids[i] = j.rec.ID
	}
	if err := m.opts.Store.DeleteDownloads(context.WithoutCancel(m.ctx), ids); err != nil {
		return err
	}
	m.mu.Lock()
	for _, j := range gone {
		m.dropJobLocked(j)
	}
	m.order = slices.DeleteFunc(m.order, func(id int64) bool { return m.jobs[id] == nil })
	used := map[int64]bool{}
	for _, j := range m.jobs {
		used[j.rec.GroupID] = true
	}
	for g := range m.groups {
		if !used[g] {
			delete(m.groups, g)
		}
	}
	m.mu.Unlock()
	for _, j := range gone {
		if j.rec.State == StateCompleted {
			continue
		}
		if !keepPartial {
			if err := os.Remove(j.rec.PartPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.log.Warn("delete part file", "path", j.rec.PartPath, "err", err)
			}
			os.Remove(filepath.Dir(j.rec.PartPath)) // only if empty
		}
		m.availabilityChanged(j.key())
	}
	m.changed(nil, true)
	return nil
}

// Move positions in the queue.
const (
	MoveTop    = "top"
	MoveUp     = "up"
	MoveDown   = "down"
	MoveBottom = "bottom"
)

// Move changes the queue position of downloads, keeping their order.
func (m *Manager) Move(ids []int64, where string) error {
	m.mu.Lock()
	sel := map[int64]bool{}
	for _, id := range ids {
		if _, ok := m.jobs[id]; !ok {
			m.mu.Unlock()
			return ErrUnknown
		}
		sel[id] = true
	}
	order := slices.Clone(m.order)
	switch where {
	case MoveTop, MoveBottom:
		var picked, rest []int64
		for _, id := range order {
			if sel[id] {
				picked = append(picked, id)
			} else {
				rest = append(rest, id)
			}
		}
		if where == MoveTop {
			order = append(picked, rest...)
		} else {
			order = append(rest, picked...)
		}
	case MoveUp:
		for i := 1; i < len(order); i++ {
			if sel[order[i]] && !sel[order[i-1]] {
				order[i], order[i-1] = order[i-1], order[i]
			}
		}
	case MoveDown:
		for i := len(order) - 2; i >= 0; i-- {
			if sel[order[i]] && !sel[order[i+1]] {
				order[i], order[i+1] = order[i+1], order[i]
			}
		}
	default:
		m.mu.Unlock()
		return fmt.Errorf("unknown position %q", where)
	}
	m.order = order
	for i, id := range order {
		m.jobs[id].rec.Position = int64(i + 1)
	}
	m.mu.Unlock()
	if err := m.opts.Store.SetDownloadPositions(context.WithoutCancel(m.ctx), order); err != nil {
		return err
	}
	m.changed(nil, true)
	m.Schedule()
	return nil
}

// --- Scheduling ------------------------------------------------------------

type candidate struct {
	j     *job
	fresh bool
}

// schedule starts queued downloads, in order, while there are free slots
// and a friend with the file is online.
func (m *Manager) schedule() {
	if m.ctx.Err() != nil {
		return
	}
	online := map[identity.PeerID]bool{}
	for _, p := range m.opts.Peers.Online() {
		if m.opts.Peers.HasFeature(p, Feature) {
			online[p] = true
		}
	}
	friends := m.friendSet()
	now := time.Now()

	m.mu.Lock()
	running := 0
	var queued []candidate
	for _, id := range m.order {
		j := m.jobs[id]
		if j.running() {
			running++
		} else if j.rec.State == StateQueued {
			queued = append(queued, candidate{j: j, fresh: now.Sub(j.holdersAt) < holdersTTL})
		}
	}
	slots := m.maxActive - running
	m.mu.Unlock()

	var changed []int64
	var nextWake time.Duration
	for _, c := range queued {
		if slots > 0 {
			if wait := c.j.notBefore.Sub(now); wait > 0 {
				// Retrying after a failure: keep its place but don't
				// block the downloads behind it.
				if nextWake == 0 || wait < nextWake {
					nextWake = wait
				}
			} else {
				if !c.fresh {
					h, err := m.opts.Store.RemoteHolders(m.ctx, c.j.rec.RootHash, c.j.rec.Size)
					if err != nil {
						return
					}
					m.mu.Lock()
					c.j.holders, c.j.holdersAt = h, now
					m.mu.Unlock()
				}
				if m.hasSource(c.j, online, friends, now) && m.start(c.j) {
					slots--
					changed = append(changed, c.j.rec.ID)
					continue
				}
			}
		}
		// Not started: waiting for a source if none is online (by the
		// holders last looked up, which is enough to show it), otherwise
		// for a slot or the end of a retry delay.
		status := ""
		if !m.hasSource(c.j, online, friends, now) {
			status = StatusWaiting
		}
		m.mu.Lock()
		if !c.j.running() && c.j.rec.State == StateQueued {
			upd := c.j.status != status
			c.j.status = status
			if status == StatusWaiting && c.j.rec.Error != "" {
				// The error came from a friend who has gone away since;
				// it isn't why the download is waiting.
				c.j.rec.Error = ""
				upd = true
			}
			if upd {
				changed = append(changed, c.j.rec.ID)
			}
		}
		m.mu.Unlock()
	}
	if nextWake > 0 {
		m.wakeIn(now, nextWake)
	}
	m.changed(changed, false)
}

// wakeIn makes sure schedule runs again within d of now. It keeps one
// timer, moved only to bring it earlier (or to rearm it once it fired),
// so passes made while a download backs off don't each add a timer.
func (m *Manager) wakeIn(now time.Time, d time.Duration) {
	at := now.Add(d)
	switch {
	case m.wakeTimer == nil:
		m.wakeTimer = time.AfterFunc(d, m.Schedule)
	case !m.wakeAt.After(now) || at.Before(m.wakeAt):
		m.wakeTimer.Reset(d)
	default:
		return
	}
	m.wakeAt = at
}

// friendSet is the current friends, for checks made per holder.
func (m *Manager) friendSet() map[identity.PeerID]bool {
	ids := m.opts.Friends()
	set := make(map[identity.PeerID]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

// hasSource reports whether a friend that has (part of) the file is
// online.
func (m *Manager) hasSource(j *job, online map[identity.PeerID]bool, friends map[identity.PeerID]bool, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for p := range m.candidates(j) {
		if online[p] && friends[p] && !now.Before(j.avoid[p]) {
			return true
		}
	}
	return false
}

// start runs a queued download; false if it's no longer queued.
func (m *Manager) start(j *job) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.running() || j.removing || j.rec.State != StateQueued || m.jobs[j.rec.ID] != j || m.ctx.Err() != nil {
		return false
	}
	ctx, cancel := context.WithCancel(m.ctx)
	j.cancel, j.done, j.stopped = cancel, make(chan struct{}), false
	m.running[j.rec.ID] = j
	j.status = StatusConnecting
	j.speed.reset()
	select {
	case <-j.wake: // drop a stale wake-up
	default:
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := m.run(ctx, j)
		cancel()
		m.ended(j, err)
	}()
	return true
}

// localError is a problem on our side (disk full, no permission): the
// download is paused with the message rather than retried.
type localError struct{ err error }

func (e localError) Error() string { return e.err.Error() }
func (e localError) Unwrap() error { return e.err }

func localf(format string, a ...any) error { return localError{fmt.Errorf(format, a...)} }

// errBadSource means a friend sent too many bad chunks.
var errBadSource = errors.New("the friend sent damaged data repeatedly")

// ended handles the end of a run.
func (m *Manager) ended(j *job, err error) {
	m.mu.Lock()
	j.cancel = nil
	if m.running[j.rec.ID] == j {
		delete(m.running, j.rec.ID)
	}
	close(j.done)
	stopped := j.stopped
	if !stopped && err != nil && j.rec.State == StateQueued {
		now := time.Now()
		var local localError
		switch {
		case errors.As(err, &local):
			m.log.Warn("download paused", "id", j.rec.ID, "name", j.rec.Name, "err", err)
			m.setStateLocked(StatePaused, err.Error(), j)
		default:
			// No friend can continue it now, or connection trouble: try
			// again after a growing delay.
			j.backoff = min(max(2*j.backoff, retryMin), retryMax)
			j.notBefore = now.Add(j.backoff)
			if !errors.Is(err, peer.ErrOffline) {
				m.log.Info("download interrupted", "id", j.rec.ID, "err", err)
				j.rec.Error = err.Error()
			}
		}
		j.status = ""
	}
	id := j.rec.ID
	m.mu.Unlock()
	m.changed([]int64{id}, false)
	m.Schedule()
}

// --- Running a download ----------------------------------------------------

func (m *Manager) setStatus(j *job, status string) {
	m.mu.Lock()
	changed := j.status != status
	j.status = status
	id := j.rec.ID
	m.mu.Unlock()
	if changed {
		m.changed([]int64{id}, false)
	}
}

// retryBusy calls fn until it returns something other than ErrBusy.
func retryBusy(ctx context.Context, fn func() error) error {
	for {
		err := fn()
		if !errors.Is(err, ErrBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(500+rand.IntN(1000)) * time.Millisecond):
		}
	}
}

// run downloads a file until it's complete, fails or is stopped.
func (m *Manager) run(ctx context.Context, j *job) error {
	m.mu.Lock()
	rec := j.rec
	m.mu.Unlock()
	if rec.Size == 0 {
		if string(index.RootHash(0, nil)) != string(rec.RootHash) {
			return m.fail(j, "this empty file's hash is wrong")
		}
		return m.complete(j, nil)
	}
	if rec.Size > index.MaxFileSize {
		// Added before the limit existed.
		return m.fail(j, ErrTooLarge.Error())
	}

	hashes := j.hashes
	if hashes == nil && rec.HasHashes {
		h, err := m.opts.Store.DownloadHashes(ctx, rec.ID)
		if err != nil {
			return err
		}
		hashes = h
	}
	sw := newSwarm(ctx, m, j)
	sw.refresh(time.Now())
	if hashes == nil {
		// Check for space before fetching the hashes: no point getting
		// them for a file that won't fit. Checked again below once we know
		// what the part file already holds.
		have := rec.DoneBytes
		if info, err := os.Stat(rec.PartPath); err == nil {
			have = max(have, info.Size()) // a part file left from before
		}
		if err := checkSpace(rec.PartPath, rec.Size-have); err != nil {
			return err
		}
		var err error
		if hashes, err = sw.fetchHashes(); err != nil {
			return err
		}
		if err := m.opts.Store.SetDownloadHashes(ctx, rec.ID, hashes); err != nil {
			return err
		}
		m.mu.Lock()
		j.rec.HasHashes = true
		m.mu.Unlock()
	}
	m.mu.Lock()
	j.hashes = hashes
	m.mu.Unlock()
	n := index.ChunkCount(rec.Size)

	if err := os.MkdirAll(filepath.Dir(rec.PartPath), 0o755); err != nil {
		return localf("can't create the folder for incomplete downloads: %w", err)
	}
	f, err := os.OpenFile(rec.PartPath, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return localf("can't create the part file: %w", err)
	}
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return localf("part file: %w", err)
	}
	m.mu.Lock()
	have := j.have
	m.mu.Unlock()
	switch {
	case have == nil && info.Size() > 0:
		// A part file left by an earlier download of the same file: keep
		// the chunks that check out.
		m.setStatus(j, StatusChecking)
		if have, err = m.adopt(ctx, f, rec.Size, hashes); err != nil {
			return err
		}
	case have == nil || info.Size() == 0:
		have = newBitfield(n) // no part file (any more): start over
	}
	done := int64(0)
	for i := range n {
		if have.has(i) {
			done += int64(chunkLen(rec.Size, i))
		}
	}
	m.mu.Lock()
	j.have, j.rec.DoneBytes = have, done
	m.mu.Unlock()

	if err := checkSpace(rec.PartPath, rec.Size-done); err != nil {
		return err
	}
	if info.Size() != rec.Size {
		makeSparse(f)
		if err := f.Truncate(rec.Size); err != nil {
			return localf("can't extend the part file: %w", err)
		}
	}

	sw.start(f, hashes)
	err = sw.run()
	if serr := m.save(j, f); serr != nil && err == nil {
		err = serr
	}
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		f = nil
		return localf("closing the part file: %w", err)
	}
	f = nil
	return m.complete(j, hashes)
}

// fail marks a download failed for good; it returns nil, so the run's end
// changes nothing else.
func (m *Manager) fail(j *job, msg string) error {
	m.mu.Lock()
	m.setStateLocked(StateFailed, msg, j)
	j.status = ""
	m.mu.Unlock()
	return nil
}

// adopt checks an existing part file's chunks against the hashes.
func (m *Manager) adopt(ctx context.Context, f *os.File, size int64, hashes []byte) (bitfield, error) {
	n := index.ChunkCount(size)
	have := newBitfield(n)
	bp := m.bufs.Get().(*[]byte)
	defer m.bufs.Put(bp)
	for i := range n {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		buf := (*bp)[:chunkLen(size, i)]
		k, err := f.ReadAt(buf, i*index.ChunkSize)
		if k < len(buf) {
			if err == nil || errors.Is(err, io.EOF) {
				break // the file ends here
			}
			return nil, localf("reading the part file: %w", err)
		}
		if sum := blake3.Sum256(buf); string(sum[:]) == string(hashes[i*index.HashSize:(i+1)*index.HashSize]) {
			have.set(i)
		}
	}
	return have, nil
}

// save syncs the part file and stores the bitfield, so only chunks that are
// on disk count after a crash.
func (m *Manager) save(j *job, f *os.File) error {
	if err := f.Sync(); err != nil {
		return localf("writing the part file: %w", err)
	}
	m.mu.Lock()
	have := slices.Clone(j.have)
	done := j.rec.DoneBytes
	id := j.rec.ID
	m.mu.Unlock()
	return m.opts.Store.SaveDownloadProgress(context.WithoutCancel(m.ctx), id, have, done)
}

// dataComing marks a download as downloading once the first bytes of this
// run arrive, which on a slow line is long before the first whole chunk.
func (m *Manager) dataComing(j *job) {
	m.mu.Lock()
	changed := j.running() && j.rec.State == StateQueued && j.status != StatusDownloading
	if changed {
		j.status, j.rec.Error = StatusDownloading, ""
	}
	id := j.rec.ID
	m.mu.Unlock()
	if changed {
		m.changed([]int64{id}, false)
	}
}

// chunkDone records a verified chunk from p.
func (m *Manager) chunkDone(j *job, i, n int64, p identity.PeerID) {
	m.mu.Lock()
	j.have.set(i)
	j.rec.DoneBytes += n
	if j.origin != nil {
		k := slices.Index(j.originPeers, p)
		if k < 0 && len(j.originPeers) < 250 {
			j.originPeers = append(j.originPeers, p)
			k = len(j.originPeers) - 1
		}
		if k >= 0 {
			j.origin[i] = byte(k + 1)
		}
	}
	j.backoff = 0
	k := j.key()
	if len(m.subs[k]) > 0 {
		m.pending[k] = append(m.pending[k], uint64(i))
	}
	m.mu.Unlock()
}

// complete moves a finished file into place (or creates it, when empty).
func (m *Manager) complete(j *job, hashes []byte) error {
	m.setStatus(j, StatusFinishing)
	m.mu.Lock()
	rec := j.rec
	m.mu.Unlock()

	m.moveMu.Lock()
	dest, err := m.place(rec)
	m.moveMu.Unlock()
	if err != nil {
		return err
	}
	now := time.Now()
	if err := m.opts.Store.CompleteDownload(context.WithoutCancel(m.ctx), rec.ID, dest, now); err != nil {
		m.log.Warn("save completed download", "id", rec.ID, "err", err)
	}
	m.mu.Lock()
	j.rec.State, j.rec.Path, j.rec.CompletedAt, j.rec.Error = StateCompleted, dest, now, ""
	j.rec.DoneBytes, j.rec.HasHashes = rec.Size, false
	j.have, j.hashes, j.status = nil, nil, ""
	j.origin, j.originPeers, j.avail = nil, nil, nil
	m.mu.Unlock()
	m.log.Info("download complete", "id", rec.ID, "path", dest, "size", rec.Size)
	if rec.Size > 0 {
		os.Remove(filepath.Dir(rec.PartPath)) // only if empty
	}
	if m.opts.Completed != nil {
		m.opts.Completed(dest, rec.Size, rec.RootHash, hashes)
	}
	m.availabilityChanged(j.key())
	return nil
}

// place moves the part file (or a new empty file) to a free name in the
// target folder. It never replaces a file: if one appears under the name
// picked before the move, the next free name is tried.
func (m *Manager) place(rec store.Download) (string, error) {
	if err := os.MkdirAll(rec.Dir, 0o755); err != nil {
		return "", localf("can't create %s: %w", rec.Dir, err)
	}
	windows := runtime.GOOS == "windows"
	for attempt := 0; ; attempt++ {
		dest, err := freePath(rec.Dir, SafeName(rec.Name, runtime.GOOS), windows)
		if err != nil {
			return "", localf("can't name the file in %s: %w", rec.Dir, err)
		}
		err = moveTo(rec, dest)
		if errors.Is(err, fs.ErrExist) && attempt < 100 {
			continue // taken since freePath looked
		}
		if err != nil {
			return "", localf("can't move the file to %s: %w", dest, err)
		}
		if rec.Size > 0 {
			// Before Completed indexes it: on Windows this changes its
			// mtime.
			markDownloaded(dest)
		}
		return dest, nil
	}
}

// moveTo moves the part file (or a new empty file) to dest, failing with
// fs.ErrExist if dest exists.
func moveTo(rec store.Download, dest string) error {
	if rec.Size == 0 {
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		return f.Close()
	}
	err := renameNoReplace(rec.PartPath, dest)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	// Probably another volume: copy, then delete the part file.
	if err := copyFile(rec.PartPath, dest); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			os.Remove(dest) // ours, half copied
		}
		return err
	}
	os.Remove(rec.PartPath)
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// checkSpace fails if the part file's volume has less than need bytes
// free, plus a margin. The part file's folder may not exist yet: then its
// nearest existing parent is checked.
func checkSpace(partPath string, need int64) error {
	if need <= 0 {
		return nil
	}
	dir := filepath.Dir(partPath)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
	if free, err := freeSpace(dir); err == nil && free < need+diskMargin {
		return localf("not enough disk space: %s needed, %s free", formatBytes(need), formatBytes(free))
	}
	return nil
}

// --- Bitfield --------------------------------------------------------------

// bitfield marks verified chunks, chunk i at bit i%8 of byte i/8.
type bitfield []byte

func newBitfield(n int64) bitfield { return make(bitfield, (n+7)/8) }

// in reports whether chunk i falls inside the bitfield. Indexes come from
// the wire, so has, set and clear ignore anything out of range.
func (b bitfield) in(i int64) bool { return i >= 0 && i/8 < int64(len(b)) }

func (b bitfield) has(i int64) bool { return b.in(i) && b[i/8]&(1<<(i%8)) != 0 }

func (b bitfield) set(i int64) {
	if b.in(i) {
		b[i/8] |= 1 << (i % 8)
	}
}

func (b bitfield) clear(i int64) {
	if b.in(i) {
		b[i/8] &^= 1 << (i % 8)
	}
}

func (b bitfield) count() int {
	n := 0
	for _, x := range b {
		for ; x != 0; x &= x - 1 {
			n++
		}
	}
	return n
}
