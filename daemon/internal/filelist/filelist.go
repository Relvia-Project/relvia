// SPDX-License-Identifier: GPL-3.0-or-later

// Package filelist keeps a copy of each friend's file list and serves ours:
// snapshot and delta sync over the peer network, filtered by share
// visibility, stored in the database, and held in memory as a folder tree
// for browsing and a fuzzy search index.
package filelist

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/zeebo/blake3"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// Feature is announced in Hello by peers that serve file lists.
const Feature = "filelist/1"

const (
	instanceKey = "filelist.instance"
	// Each list's tombstones are pruned beyond this many, at startup and
	// every pruneEvery.
	keepTombstones = 200_000
	pruneEvery     = 24 * time.Hour
	// maxFiles caps one friend's list, so a misbehaving friend can't
	// exhaust memory.
	maxFiles = 5_000_000
)

// Peers is the part of the peer manager the service uses.
type Peers interface {
	Send(id identity.PeerID, env *pb.Envelope) error
	OpenStream(ctx context.Context, id identity.PeerID) (*quic.Stream, error)
	HasFeature(id identity.PeerID, feature string) bool
	Online() []identity.PeerID
}

// Options configure a Service.
type Options struct {
	Log   *slog.Logger
	Store *store.Store
	Peers Peers
	// Shares returns our shares (with their visibility).
	Shares func() []store.Share
	// Friends returns the current friends.
	Friends func() []identity.PeerID
	// OnChange is called when a friend's list (or its sync state) changes.
	OnChange func(peer identity.PeerID)
	// OnServe, if set, is called when a friend asks for our list: before
	// it's served (holding its slot meanwhile), or after the request was
	// refused as busy. For tests.
	OnServe func(peer identity.PeerID, busy bool)
	// OnBatch, if set, is called before each batch of a friend's list is
	// stored (full: part of a snapshot); an error fails the transfer. For
	// tests.
	OnBatch func(peer identity.PeerID, full bool) error
}

// Sync states of a friend's list.
const (
	StateNone    = "none"    // never received
	StateSyncing = "syncing" // a transfer is running
	StateSynced  = "synced"
	StateError   = "error" // the last transfer failed; the stored copy is kept
)

// Service is the file-list component.
type Service struct {
	opts     Options
	log      *slog.Logger
	instance []byte
	ix       *search.Index

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	ready  atomic.Bool // stored lists are loaded

	notify chan struct{} // our list changed

	mu       sync.Mutex
	serving  map[identity.PeerID]bool // friends we're sending our list to
	owners   map[identity.PeerID]uint32
	ownerIDs []identity.PeerID
	lists    map[identity.PeerID]*list
	// told is the view and revision each friend last got from us, in an
	// update or a transfer: announce skips friends it would tell nothing
	// new.
	told map[identity.PeerID]version
	// spare is each friend's second search-index owner, for a full
	// snapshot being staged; it trades places with owners when the
	// snapshot is complete. ownerIDs maps both back to the friend.
	spare map[identity.PeerID]uint32

	only onlyCopies
}

// list is a friend's list in memory.
type list struct {
	peer     identity.PeerID
	owner    uint32
	view     []byte
	rev      int64
	syncedAt time.Time
	gen      int64 // the stored generation of the files (store.RemoteList)
	shares   map[int64]*rshare
	files    int64
	bytes    int64
	// staged is a full snapshot still arriving, under the spare owner: the
	// files above stay in use until it's complete and swapped in.
	staged *list

	state   string
	err     string
	running bool          // a fetch is in progress
	again   bool          // fetch again when it finishes
	wake    chan struct{} // ends a wait before retrying
}

type rshare struct {
	id   int64
	name string
	dirs map[string]*dirNode // by '/'-separated path, "" = the root
}

type dirNode struct {
	files   map[string]search.DocID
	subdirs map[string]struct{}
	nfiles  int64 // in this folder and below
	nbytes  int64
	// The names of subdirs and files in browsing order, built when first
	// needed and dropped (nil) when either changes, so paging through a
	// large folder doesn't sort it again for every page.
	sortedDirs, sortedFiles []string
}

func (d *dirNode) setFile(name string, id search.DocID) {
	if _, ok := d.files[name]; !ok {
		d.sortedFiles = nil
	}
	d.files[name] = id
}

func (d *dirNode) removeFile(name string) {
	delete(d.files, name)
	d.sortedFiles = nil
}

func (d *dirNode) addSubdir(name string) {
	d.subdirs[name] = struct{}{}
	d.sortedDirs = nil
}

func (d *dirNode) removeSubdir(name string) {
	delete(d.subdirs, name)
	d.sortedDirs = nil
}

// dirNames returns the subfolder names in browsing order.
func (d *dirNode) dirNames() []string {
	if d.sortedDirs == nil {
		d.sortedDirs = sortedNames(d.subdirs)
	}
	return d.sortedDirs
}

// fileNames returns the file names in browsing order.
func (d *dirNode) fileNames() []string {
	if d.sortedFiles == nil {
		d.sortedFiles = sortedNames(d.files)
	}
	return d.sortedFiles
}

// New creates the service; call Start to load stored lists and run it.
// Transfers stop when ctx ends.
func New(ctx context.Context, opts Options) *Service {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Service{
		ctx:     ctx,
		cancel:  cancel,
		opts:    opts,
		log:     opts.Log,
		ix:      search.New(),
		serving: map[identity.PeerID]bool{},
		notify:  make(chan struct{}, 1),
		owners:  map[identity.PeerID]uint32{},
		spare:   map[identity.PeerID]uint32{},
		told:    map[identity.PeerID]version{},
		lists:   map[identity.PeerID]*list{},
		only:    onlyCopies{wait: onlyWait, results: map[string]*onlyResult{}},
	}
}

// Start loads friends' stored lists, fetches the changes of friends
// already connected and starts announcing our changes. Lists of people who
// are no longer friends are deleted.
func (s *Service) Start() error {
	ctx := s.ctx
	inst, ok, err := s.opts.Store.Setting(ctx, instanceKey)
	if err != nil {
		return err
	}
	if !ok {
		b := make([]byte, 16)
		rand.Read(b)
		inst = string(b)
		if err := s.opts.Store.SetSetting(ctx, instanceKey, inst); err != nil {
			return err
		}
	}
	s.instance = []byte(inst)
	if err := s.pruneTombstones(ctx); err != nil {
		s.log.Warn("prune removal records", "err", err)
	}

	stored, err := s.opts.Store.RemoteLists(ctx)
	if err != nil {
		return err
	}
	friends := s.opts.Friends()
	start := time.Now()
	total := 0
	for _, rl := range stored {
		if !slices.Contains(friends, rl.Peer) {
			if err := s.opts.Store.ClearRemoteList(ctx, rl.Peer); err != nil {
				return err
			}
			continue
		}
		// Rows of a snapshot that never finished, or of a replaced one
		// whose deletion was cut short.
		if err := s.opts.Store.DropRemoteGens(ctx, rl.Peer, rl.Gen); err != nil {
			return err
		}
		n, err := s.load(ctx, rl)
		if err != nil {
			return err
		}
		total += n
	}
	if err := s.ix.Commit(); err != nil {
		return err
	}
	if total > 0 {
		s.log.Info("friends' file lists loaded", "files", total, "took", time.Since(start).Round(time.Millisecond))
	}
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.announceLoop()
	}()
	go func() {
		defer s.wg.Done()
		s.pruneLoop(pruneEvery, s.pruneTombstones)
	}()
	s.ready.Store(true)
	for _, p := range s.opts.Peers.Online() {
		s.PeerConnected(p)
	}
	return nil
}

// Stop ends transfers and waits for them.
func (s *Service) Stop() {
	s.cancel()
	s.wg.Wait()
}

// load reads a stored list into memory.
func (s *Service) load(ctx context.Context, rl store.RemoteList) (int, error) {
	shares, err := s.opts.Store.RemoteShares(ctx, rl.Peer)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	l := s.listLocked(rl.Peer)
	l.view, l.rev, l.syncedAt, l.gen = rl.View, rl.Revision, rl.SyncedAt, rl.Gen
	if len(rl.View) > 0 {
		l.state = StateSynced
	}
	for _, sh := range shares {
		l.share(sh.ID).name = sh.Name
	}
	s.mu.Unlock()
	n := 0
	var batch []store.RemoteChange
	flush := func() {
		s.mu.Lock()
		s.applyLocked(l, batch)
		s.mu.Unlock()
		batch = batch[:0]
	}
	err = s.opts.Store.RemoteFiles(ctx, rl.Peer, func(f store.RemoteFile) error {
		batch = append(batch, store.RemoteChange{RemoteFile: f})
		n++
		if len(batch) == 5000 {
			flush()
		}
		return nil
	})
	flush()
	return n, err
}

// listLocked returns a friend's list, creating an empty one.
func (s *Service) listLocked(peer identity.PeerID) *list {
	if l, ok := s.lists[peer]; ok {
		return l
	}
	owner, ok := s.owners[peer]
	if !ok {
		owner = uint32(len(s.ownerIDs))
		s.owners[peer] = owner
		s.ownerIDs = append(s.ownerIDs, peer)
	}
	l := &list{peer: peer, owner: owner, shares: map[int64]*rshare{}, state: StateNone, wake: make(chan struct{}, 1)}
	s.lists[peer] = l
	return l
}

func (l *list) share(id int64) *rshare {
	sh, ok := l.shares[id]
	if !ok {
		sh = &rshare{id: id, dirs: map[string]*dirNode{"": newDir()}}
		l.shares[id] = sh
	}
	return sh
}

func newDir() *dirNode {
	return &dirNode{files: map[string]search.DocID{}, subdirs: map[string]struct{}{}}
}

// dir returns a folder node, creating it and its parents.
func (sh *rshare) dir(p string) *dirNode {
	if d, ok := sh.dirs[p]; ok {
		return d
	}
	d := newDir()
	sh.dirs[p] = d
	parent, name := splitDir(p)
	sh.dir(parent).addSubdir(name)
	return d
}

// splitDir splits "a/b/c" into "a/b" and "c" ("a" into "" and "a").
func splitDir(p string) (parent, name string) {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i], p[i+1:]
		}
	}
	return "", p
}

// addTotals adjusts the totals of a folder and its parents.
func (sh *rshare) addTotals(p string, files, bytes int64) {
	for {
		d := sh.dirs[p]
		d.nfiles += files
		d.nbytes += bytes
		if p == "" {
			return
		}
		p, _ = splitDir(p)
	}
}

// prune removes a folder, and then its parents, while they're empty.
func (sh *rshare) prune(p string) {
	for p != "" {
		d := sh.dirs[p]
		if d == nil || len(d.files) > 0 || len(d.subdirs) > 0 {
			return
		}
		delete(sh.dirs, p)
		parent, name := splitDir(p)
		sh.dirs[parent].removeSubdir(name)
		p = parent
	}
}

// pendingID marks a name whose document is added at the end of a batch.
const pendingID = ^search.DocID(0)

// applyLocked applies changes to the in-memory tree and the search index.
// Call ix.Commit afterwards for prefix and typo matches on new names.
func (s *Service) applyLocked(l *list, changes []store.RemoteChange) {
	type key struct {
		share     int64
		dir, name string
	}
	var remove []search.DocID
	var add []search.Doc
	var keys []key
	pending := map[key]int{} // index into add
	// drop takes a file out of a folder (an indexed one, or one added
	// earlier in this batch).
	drop := func(sh *rshare, d *dirNode, k key) {
		id, ok := d.files[k.name]
		if !ok {
			return
		}
		var size int64
		if id == pendingID {
			i := pending[k]
			size = add[i].Size
			delete(pending, k)
		} else {
			doc, _ := s.ix.Doc(id)
			size = doc.Size
			remove = append(remove, id)
		}
		d.removeFile(k.name)
		sh.addTotals(k.dir, -1, -size)
		l.files--
		l.bytes -= size
	}
	for _, c := range changes {
		sh := l.share(c.ShareID)
		k := key{c.ShareID, c.Dir, c.Name}
		if c.Removed {
			if d := sh.dirs[c.Dir]; d != nil {
				drop(sh, d, k)
				sh.prune(c.Dir)
			}
			continue
		}
		d := sh.dir(c.Dir)
		drop(sh, d, k)
		doc := search.Doc{Owner: l.owner, Share: uint32(c.ShareID), Dir: c.Dir, Name: c.Name,
			Size: c.Size, Mtime: c.Mtime}
		copy(doc.Hash[:], c.RootHash)
		pending[k] = len(add)
		add = append(add, doc)
		keys = append(keys, k)
		d.setFile(c.Name, pendingID)
		sh.addTotals(c.Dir, 1, c.Size)
		l.files++
		l.bytes += c.Size
	}
	// Removals first: an updated file's old ID must not be found again.
	s.ix.Remove(remove...)
	var live []search.Doc
	var liveKeys []key
	for i, k := range keys {
		if pending[k] == i {
			live = append(live, add[i])
			liveKeys = append(liveKeys, k)
		}
	}
	ids := s.ix.AddBatch(live)
	for i, k := range liveKeys {
		l.shares[k.share].dirs[k.dir].setFile(k.name, ids[i])
	}
}

// dropSharesLocked removes shares that a completed sync no longer lists,
// and sets the names of the rest.
func (s *Service) dropSharesLocked(l *list, shares []*pb.SharedFolder) {
	keep := map[int64]string{}
	for _, sh := range shares {
		keep[int64(sh.Id)] = sh.Name
	}
	for id, sh := range l.shares {
		if name, ok := keep[id]; ok {
			sh.name = name
			continue
		}
		var ids []search.DocID
		for _, d := range sh.dirs {
			for _, id := range d.files {
				ids = append(ids, id)
			}
		}
		s.ix.Remove(ids...)
		root := sh.dirs[""]
		l.files -= root.nfiles
		l.bytes -= root.nbytes
		delete(l.shares, id)
	}
	for id, name := range keep {
		l.share(id).name = name
	}
}

// clearLocked empties a list in memory.
func (s *Service) clearLocked(l *list) {
	s.discardStagedLocked(l)
	s.dropSharesLocked(l, nil)
	l.view, l.rev, l.gen, l.files, l.bytes = nil, 0, 0, 0, 0
}

// stageLocked starts a full snapshot of l: an empty list under the
// friend's spare owner, which searches skip, stored as the next
// generation.
func (s *Service) stageLocked(l *list) *list {
	s.discardStagedLocked(l)
	owner, ok := s.spare[l.peer]
	if !ok {
		owner = uint32(len(s.ownerIDs))
		s.spare[l.peer] = owner
		s.ownerIDs = append(s.ownerIDs, l.peer)
	}
	l.staged = &list{peer: l.peer, owner: owner, gen: l.gen + 1, shares: map[int64]*rshare{}}
	return l.staged
}

// discardStagedLocked drops an unfinished snapshot from memory.
func (s *Service) discardStagedLocked(l *list) {
	if l.staged != nil {
		s.dropSharesLocked(l.staged, nil)
		l.staged = nil
	}
}

// swapLocked replaces l's files with its completed snapshot.
func (s *Service) swapLocked(l *list) {
	st := l.staged
	l.staged = nil
	s.dropSharesLocked(l, nil)
	s.owners[l.peer], s.spare[l.peer] = st.owner, l.owner
	l.owner, l.gen, l.shares, l.files, l.bytes = st.owner, st.gen, st.shares, st.files, st.bytes
}

// Forget deletes a friend's list (they were removed or blocked).
func (s *Service) Forget(ctx context.Context, peer identity.PeerID) error {
	s.mu.Lock()
	if l, ok := s.lists[peer]; ok {
		s.clearLocked(l)
		delete(s.lists, peer)
	}
	delete(s.told, peer)
	s.mu.Unlock()
	return s.opts.Store.ClearRemoteList(ctx, peer)
}

// FriendsChanged drops the lists of people who are no longer friends.
func (s *Service) FriendsChanged() {
	if !s.ready.Load() {
		return
	}
	friends := s.opts.Friends()
	s.mu.Lock()
	var gone []identity.PeerID
	for p := range s.lists {
		if !slices.Contains(friends, p) {
			gone = append(gone, p)
		}
	}
	s.mu.Unlock()
	for _, p := range gone {
		if err := s.Forget(s.ctx, p); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("forget file list", "peer", p.Fingerprint(), "err", err)
		}
	}
}

// view identifies what we share with a friend: this database's instance
// and the visible shares with their names. A different view than the one
// a friend holds means they need a full snapshot.
func (s *Service) view(shares []store.Share) []byte {
	h := blake3.New()
	h.Write(s.instance)
	var b [8]byte
	for _, sh := range shares {
		binary.BigEndian.PutUint64(b[:], uint64(sh.ID))
		h.Write(b[:])
		binary.BigEndian.PutUint64(b[:], uint64(len(sh.Name)))
		h.Write(b[:])
		h.Write([]byte(sh.Name))
	}
	return h.Sum(nil)[:16]
}

// visible lists the shares a friend can see, by ID.
func (s *Service) visible(peer identity.PeerID) []store.Share {
	var out []store.Share
	for _, sh := range s.opts.Shares() {
		if sh.AllFriends || slices.Contains(sh.Friends, peer) {
			out = append(out, sh)
		}
	}
	slices.SortFunc(out, func(a, b store.Share) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (s *Service) changed(peer identity.PeerID) {
	if s.opts.OnChange != nil {
		s.opts.OnChange(peer)
	}
}
