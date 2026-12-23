// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// DefaultIgnore lists name patterns (path.Match syntax, case-insensitive)
// that are never shared. Dotfiles and files with the OS hidden or system
// attribute are skipped as well.
var DefaultIgnore = []string{
	"*.part", "*.relvia-part", "*.tmp", "*.crdownload", "~$*",
	"thumbs.db", "desktop.ini", "$recycle.bin", "system volume information",
	// The daemon's keys and database, should a copy lie outside its
	// folders (see Options.OwnFiles).
	"identity-key*.pem", "control-key.pem", "relvia.db*",
}

// DefaultThreads is the per-volume file concurrency when a share doesn't set
// one. Reads within a file are sequential, so 2 keeps spinning disks from
// thrashing while still overlapping I/O and hashing on SSDs.
const DefaultThreads = 2

// Store is the part of *store.Store the indexer uses.
type Store interface {
	DirFileStats(ctx context.Context, shareID int64, dir string) (map[string]store.FileStat, error)
	IndexedDirs(ctx context.Context, shareID int64, under string) ([]string, error)
	RemoveDirs(ctx context.Context, shareID int64, dirs []string) (int64, error)
	PutFiles(ctx context.Context, files []store.IndexedFile) (int64, error)
	RemoveFiles(ctx context.Context, shareID int64, relPaths []string) (int64, error)
}

// Options configure an Indexer.
type Options struct {
	Store  Store
	Log    *slog.Logger
	Ignore []string // extra patterns on top of DefaultIgnore
	// OwnFiles lists folders whose own files are never indexed, even
	// inside a share (their subfolders may be): the daemon's data and
	// config folders. Exclude lists folders never indexed at all: its log
	// folder.
	OwnFiles []string
	Exclude  []string
	// OnPublish is called after files are added or removed, with the new
	// index revision.
	OnPublish func(rev int64)
	// OnDir, if set, is called for every directory a scan walks (absolute
	// path, the share root included), so a watcher can follow it.
	OnDir func(shareID int64, dir string)
	// MaxWatches caps the folders watched with per-folder watches
	// (inotify); 0 = half the system limit.
	MaxWatches int
	// NoLowPriority keeps hashing threads at normal priority (tests).
	NoLowPriority bool
}

// Status is a snapshot of indexing progress. Counters cover the current
// burst of activity and reset when the indexer goes idle and starts again.
type Status struct {
	State       string // idle, scanning, hashing or paused
	FilesTotal  int64  // files to hash, counted before hashing starts
	FilesDone   int64
	BytesTotal  int64
	BytesDone   int64
	BytesPerSec float64
	CurrentPath string // a file being hashed (absolute), if any
	Errors      int64  // files that couldn't be read
	ShareErrors map[int64]string
}

// Indexer scans and hashes shares.
type Indexer struct {
	opts     Options
	ignore   atomic.Pointer[[]string] // lower-case patterns, DefaultIgnore first
	ownFiles []string                 // Options.OwnFiles, canonical (see canonical)
	exclude  []string                 // Options.Exclude, canonical
	gate     *gate
	ctx      context.Context

	wg sync.WaitGroup // running share jobs, which wait for their hashing

	mu      sync.Mutex
	closed  bool // Wait was called: no new scans
	jobs    map[int64]*shareJob
	vols    map[string]chan struct{}
	errs    map[int64]string
	current string
	started time.Time // when hashing began; zero while only counting
	active  int       // running share jobs
	hashing int       // files being hashed

	// Files still being written (see settle.go), by absolute path.
	touched      map[string]time.Time // when a watcher last saw them change
	touchedSwept time.Time
	postponed    map[string]bool // not hashed yet, to be looked at again
	settleTime   time.Duration
	settleSize   int64

	badNames map[string]bool // paths warned about by checkName

	filesTotal, filesDone, bytesTotal, bytesDone, errCount atomic.Int64
}

type shareJob struct {
	share   store.Share
	pending map[string]bool // subdirs to scan; "" = whole share
	running bool
	cancel  context.CancelFunc
}

// New creates an indexer. Scans run until ctx is cancelled.
func New(ctx context.Context, opts Options) *Indexer {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	ix := &Indexer{
		opts: opts,
		gate: newGate(),
		ctx:  ctx,
		jobs: map[int64]*shareJob{},
		vols: map[string]chan struct{}{},
		errs: map[int64]string{},

		touched:    map[string]time.Time{},
		postponed:  map[string]bool{},
		settleTime: settleTime,
		settleSize: settleSize,
	}
	ix.SetIgnore(opts.Ignore)
	for _, d := range opts.OwnFiles {
		ix.ownFiles = append(ix.ownFiles, canonical(d))
	}
	for _, d := range opts.Exclude {
		ix.exclude = append(ix.exclude, canonical(d))
	}
	return ix
}

// SetIgnore replaces the patterns ignored on top of DefaultIgnore. Files
// already indexed that now match go at the next full scan of their share.
func (ix *Indexer) SetIgnore(extra []string) {
	var all []string
	for _, p := range append(append([]string{}, DefaultIgnore...), extra...) {
		all = append(all, strings.ToLower(p))
	}
	ix.ignore.Store(&all)
}

// ValidPattern reports whether p can be used as an ignore pattern: a file
// or folder name, with * ? and [...] wildcards.
func ValidPattern(p string) bool {
	if p == "" || len(p) > 256 || strings.ContainsAny(p, "/\\\x00") {
		return false
	}
	_, err := path.Match(p, "")
	return err == nil
}

// Scan queues a scan of subdir ('/'-separated, relative; "" for all) of a
// share. Requests for a share that's already scanning are merged and run
// when the current scan ends.
func (ix *Indexer) Scan(sh store.Share, subdir string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.scanLocked(sh, subdir)
}

func (ix *Indexer) scanLocked(sh store.Share, subdir string) {
	subdir = strings.Trim(path.Clean("/"+subdir), "/")
	j := ix.jobs[sh.ID]
	if j == nil {
		j = &shareJob{pending: map[string]bool{}}
		ix.jobs[sh.ID] = j
	}
	j.share = sh
	j.pending[subdir] = true
	if j.running || ix.closed {
		return
	}
	j.running = true
	ctx, cancel := context.WithCancel(ix.ctx)
	j.cancel = cancel
	if ix.active == 0 {
		ix.resetCounters()
	}
	ix.active++
	ix.wg.Add(1)
	go func() {
		defer ix.wg.Done()
		ix.runJob(ctx, sh.ID, j)
	}()
}

// Wait stops new scans from starting and waits for running ones to end,
// their hashing and database writes included. Cancel the indexer's
// context first, or this waits for the scans to finish.
func (ix *Indexer) Wait() {
	ix.mu.Lock()
	ix.closed = true
	ix.mu.Unlock()
	ix.wg.Wait()
}

// Forget cancels any scan of a share and drops its queued work.
func (ix *Indexer) Forget(shareID int64) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if j := ix.jobs[shareID]; j != nil {
		j.cancel()
		delete(ix.jobs, shareID)
	}
	delete(ix.errs, shareID)
}

// Pause stops hashing at the next chunk boundary; Resume continues.
func (ix *Indexer) Pause()  { ix.gate.setPaused(true) }
func (ix *Indexer) Resume() { ix.gate.setPaused(false) }

// Status returns current progress.
func (ix *Indexer) Status() Status {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	st := Status{
		State:       "idle",
		FilesTotal:  ix.filesTotal.Load(),
		FilesDone:   ix.filesDone.Load(),
		BytesTotal:  ix.bytesTotal.Load(),
		BytesDone:   ix.bytesDone.Load(),
		Errors:      ix.errCount.Load(),
		CurrentPath: ix.current,
		ShareErrors: map[int64]string{},
	}
	for k, v := range ix.errs {
		st.ShareErrors[k] = v
	}
	switch {
	case ix.gate.isPaused():
		st.State = "paused"
	case ix.hashing > 0:
		st.State = "hashing"
	case ix.active > 0:
		st.State = "scanning"
	}
	if el := time.Since(ix.started).Seconds(); ix.active > 0 && !ix.started.IsZero() && el > 0.5 {
		st.BytesPerSec = float64(st.BytesDone) / el
	}
	return st
}

func (ix *Indexer) resetCounters() {
	ix.filesTotal.Store(0)
	ix.filesDone.Store(0)
	ix.bytesTotal.Store(0)
	ix.bytesDone.Store(0)
	ix.errCount.Store(0)
	ix.started = time.Time{}
}

func (ix *Indexer) runJob(ctx context.Context, id int64, j *shareJob) {
	defer j.cancel()
	for {
		ix.mu.Lock()
		if len(j.pending) == 0 || ctx.Err() != nil {
			j.running = false
			ix.active--
			ix.mu.Unlock()
			return
		}
		sh := j.share
		var dirs []string
		if j.pending[""] {
			dirs = []string{""}
		} else {
			for d := range j.pending {
				dirs = append(dirs, d)
			}
		}
		j.pending = map[string]bool{}
		ix.mu.Unlock()

		for _, d := range dirs {
			if err := ix.scan(ctx, sh, d); err != nil && ctx.Err() == nil {
				ix.opts.Log.Warn("scan failed", "share", sh.Path, "dir", d, "err", err)
			}
		}
	}
}

type walked struct {
	rel  string
	abs  string
	stat store.FileStat
}

func (ix *Indexer) ignored(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	lower := strings.ToLower(name)
	for _, p := range *ix.ignore.Load() {
		if ok, _ := path.Match(p, lower); ok {
			return true
		}
	}
	return false
}

// StatOf is what the index records about a file to notice changes: size,
// modification time and (on Unix) device and inode.
func StatOf(info fs.FileInfo) store.FileStat { return statOf(info) }

func statOf(info fs.FileInfo) store.FileStat {
	return store.FileStat{Size: info.Size(), MtimeNs: info.ModTime().UnixNano(), FileID: fileID(info)}
}

// scan brings the index for one subdirectory of a share up to date. It
// works one folder at a time: each folder's entries are compared with that
// folder's cached rows, and changed files stream into the hashing pipeline,
// so memory doesn't grow with the size of the share. A first pass only
// counts the changed files, so progress and time left cover the whole scan
// from the start rather than the few files queued ahead of the hashers.
func (ix *Indexer) scan(ctx context.Context, sh store.Share, subdir string) error {
	rootInfo, err := os.Stat(sh.Path)
	if err != nil || !rootInfo.IsDir() {
		// Never treat a missing root (unmounted drive, offline NAS) as "all
		// files deleted": keep the index and report the problem.
		msg := "folder not found"
		if err != nil {
			msg = err.Error()
		}
		ix.setShareError(sh.ID, msg)
		return errorf("share root %s: %s", sh.Path, msg)
	}
	ix.setShareError(sh.ID, "")
	if !ix.indexable(sh.Path, subdir) {
		return nil // under an ignored, hidden or symlinked folder
	}

	w := &walker{
		ix:      ix,
		sh:      sh,
		private: ix.privateIn(sh.Path),
		visited: map[string]bool{},
		hash:    ix.startHashing(ctx, sh, rootInfo),
	}
	abs := filepath.Join(sh.Path, filepath.FromSlash(subdir))
	werr := w.count(ctx, subdir, abs)
	if werr == nil {
		werr = w.walk(ctx, subdir, abs)
	}
	if werr == nil {
		werr = w.flushRemovals(ctx, true)
	}
	if werr == nil {
		werr = w.removeVanishedDirs(ctx, subdir)
	}
	herr := w.hash.finish()
	if werr != nil {
		return werr
	}
	if herr != nil {
		return herr
	}
	return ctx.Err()
}

// indexable reports whether subdir lies under folders a full scan would
// walk into (no ignored, hidden, symlinked or excluded folder on the way).
// A recursive watcher reports changes everywhere, including inside folders
// that aren't shared. Changes to the daemon's own files (OwnFiles) are
// ignored too: they're its database writes.
func (ix *Indexer) indexable(root, subdir string) bool {
	if subdir == "" {
		return true
	}
	if ix.privateIn(root).excludesFiles(subdir) {
		return false
	}
	p := root
	for _, part := range strings.Split(subdir, "/") {
		if ix.ignored(part) {
			return false
		}
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if err != nil {
			return true // gone: let the scan drop what was indexed there
		}
		if info.Mode()&fs.ModeSymlink != 0 || systemHidden(info) {
			return false
		}
	}
	return true
}

// walker holds the state of one scan.
type walker struct {
	ix       *Indexer
	sh       store.Share
	private  private // not indexed
	hash     *hashPipeline
	visited  map[string]bool // folders listed successfully
	failed   []string        // folders that couldn't be listed: keep their entries
	removals []string        // rel paths of deleted files, not yet committed
}

const removalBatch = 1000

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

type dirFile struct {
	name string
	stat store.FileStat
}

// dirList is what a folder holds that the index cares about.
type dirList struct {
	readErr  error // the folder couldn't be listed (fs.ErrNotExist: gone)
	excluded bool  // an excluded folder: listed as empty
	files    []dirFile
	subdirs  []string
	cached   map[string]store.FileStat // the folder's indexed files
}

// list reads one folder and its indexed files. Only a database error is
// returned as err; a folder that can't be read sets readErr.
func (w *walker) list(ctx context.Context, rel, abs string) (dirList, error) {
	// A share inside an excluded folder counts as empty, so what was
	// indexed there goes. (Excluded folders within it aren't walked.)
	l := dirList{excluded: w.private.excludesDir(rel)}
	ownFiles := w.private.excludesFiles(rel)
	var entries []os.DirEntry
	if !l.excluded {
		if entries, l.readErr = os.ReadDir(abs); l.readErr != nil {
			return l, nil
		}
	}
	var err error
	if l.cached, err = w.ix.opts.Store.DirFileStats(ctx, w.sh.ID, rel); err != nil {
		return l, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.Type()&fs.ModeSymlink != 0 || w.ix.ignored(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || systemHidden(info) {
			continue
		}
		if e.IsDir() {
			if !w.private.excludesDir(joinRel(rel, name)) {
				l.subdirs = append(l.subdirs, name)
			}
			continue
		}
		if ownFiles || !info.Mode().IsRegular() || info.Size() > MaxFileSize {
			continue
		}
		l.files = append(l.files, dirFile{name, statOf(info)})
	}
	return l, nil
}

// changed reports whether a file differs from what the index holds.
func (l *dirList) changed(f dirFile) bool {
	c, ok := l.cached[f.name]
	return !ok || c != f.stat
}

// count adds the files under rel that walk will hash to the progress
// totals, without reading them.
func (w *walker) count(ctx context.Context, rel, abs string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l, err := w.list(ctx, rel, abs)
	if err != nil || l.readErr != nil {
		return err
	}
	for _, f := range l.files {
		if l.changed(f) && !w.ix.unsettled(filepath.Join(abs, f.name), f.stat) {
			w.hash.expect(f.stat.Size)
		}
	}
	subdirs := l.subdirs
	l = dirList{}
	for _, name := range subdirs {
		if err := w.count(ctx, joinRel(rel, name), filepath.Join(abs, name)); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) walk(ctx context.Context, rel, abs string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l, err := w.list(ctx, rel, abs)
	if err != nil {
		return err
	}
	if l.readErr != nil {
		if errors.Is(l.readErr, fs.ErrNotExist) {
			return nil // gone: removeVanishedDirs drops its files
		}
		w.ix.opts.Log.Debug("can't list folder", "path", abs, "err", l.readErr)
		w.failed = append(w.failed, rel)
		return nil
	}
	w.visited[rel] = true
	if !l.excluded && w.ix.opts.OnDir != nil {
		w.ix.opts.OnDir(w.sh.ID, abs)
	}
	present := make(map[string]bool, len(l.files))
	for _, f := range l.files {
		present[f.name] = true
		w.ix.checkName(abs, f.name)
		if l.changed(f) {
			file := walked{rel: joinRel(rel, f.name), abs: filepath.Join(abs, f.name), stat: f.stat}
			if w.ix.unsettled(file.abs, file.stat) {
				w.ix.postpone(w.sh.ID, file)
				continue
			}
			if !w.hash.feed(ctx, file) {
				return ctx.Err()
			}
		}
	}
	for name := range l.cached {
		if !present[name] {
			w.removals = append(w.removals, joinRel(rel, name))
		}
	}
	if err := w.flushRemovals(ctx, false); err != nil {
		return err
	}
	subdirs := l.subdirs
	l, present = dirList{}, nil
	for _, name := range subdirs {
		w.ix.checkName(abs, name)
		if err := w.walk(ctx, joinRel(rel, name), filepath.Join(abs, name)); err != nil {
			return err
		}
	}
	return nil
}

// checkName warns, once per run, about a file or folder in dir whose name
// isn't valid UTF-8: friends see it with codes in it (filelist.listName),
// until it's renamed. The log shows the invalid bytes as \xNN.
func (ix *Indexer) checkName(dir, name string) {
	if utf8.ValidString(name) {
		return
	}
	p := filepath.Join(dir, name)
	ix.mu.Lock()
	seen := ix.badNames[p]
	if !seen {
		if ix.badNames == nil {
			ix.badNames = map[string]bool{}
		}
		ix.badNames[p] = true
	}
	ix.mu.Unlock()
	if !seen {
		ix.opts.Log.Warn("name isn't valid UTF-8, friends see it escaped; rename it to fix that", "path", p)
	}
}

func (w *walker) flushRemovals(ctx context.Context, force bool) error {
	if len(w.removals) == 0 || (!force && len(w.removals) < removalBatch) {
		return nil
	}
	rev, err := w.ix.opts.Store.RemoveFiles(ctx, w.sh.ID, w.removals)
	w.removals = w.removals[:0]
	if err != nil {
		return err
	}
	w.ix.publish(rev)
	return nil
}

// removeVanishedDirs drops indexed files in folders under subdir that the
// walk didn't reach: deleted, renamed away, or now hidden or ignored.
// Folders that couldn't be listed (and everything below them) are kept.
func (w *walker) removeVanishedDirs(ctx context.Context, subdir string) error {
	dirs, err := w.ix.opts.Store.IndexedDirs(ctx, w.sh.ID, subdir)
	if err != nil {
		return err
	}
	var gone []string
	for _, d := range dirs {
		if w.visited[d] {
			continue
		}
		keep := false
		for _, f := range w.failed {
			if d == f || strings.HasPrefix(d, f+"/") || f == "" {
				keep = true
				break
			}
		}
		if !keep {
			gone = append(gone, d)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	rev, err := w.ix.opts.Store.RemoveDirs(ctx, w.sh.ID, gone)
	if err != nil {
		return err
	}
	w.ix.publish(rev)
	return nil
}

func (ix *Indexer) setShareError(id int64, msg string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if msg == "" {
		delete(ix.errs, id)
	} else {
		ix.errs[id] = msg
	}
}

func (ix *Indexer) publish(rev int64) {
	if ix.opts.OnPublish != nil {
		ix.opts.OnPublish(rev)
	}
}

// volume returns the per-volume concurrency semaphore.
func (ix *Indexer) volume(sh store.Share, rootInfo fs.FileInfo) chan struct{} {
	key := volumeKey(sh.Path, rootInfo)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	sem := ix.vols[key]
	if sem == nil {
		n := sh.Threads
		if n <= 0 {
			n = DefaultThreads
		}
		sem = make(chan struct{}, n)
		ix.vols[key] = sem
	}
	return sem
}

const (
	batchFiles = 256
	batchDelay = 2 * time.Second
	maxRetries = 3
)

// hashPipeline hashes files fed to it on a per-volume worker pool and
// commits them to the store in batches.
type hashPipeline struct {
	ix   *Indexer
	in   chan walked
	errc chan error

	// Files and bytes counted ahead (expect) and fed so far. Files can
	// change between the two passes: totals grow when more is fed than was
	// counted, and shrink by what was counted but never fed.
	counted, countedBytes, fed, fedBytes int64
}

func (ix *Indexer) startHashing(ctx context.Context, sh store.Share, rootInfo fs.FileInfo) *hashPipeline {
	sem := ix.volume(sh, rootInfo)
	threads := cap(sem)
	cpu := max(1, runtime.NumCPU()/threads)
	h := newHasher(cpu, ix.gate, func(n int64) { ix.bytesDone.Add(n) })
	p := &hashPipeline{ix: ix, in: make(chan walked, threads), errc: make(chan error, 1)}

	out := make(chan store.IndexedFile)
	var wg sync.WaitGroup
	for range threads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !ix.opts.NoLowPriority {
				lowerThreadPriority()
			}
			for w := range p.in {
				if f, ok := ix.hashOne(ctx, h, sem, sh, w); ok {
					select {
					case out <- f:
					case <-ctx.Done():
					}
				}
			}
		}()
	}
	go func() { wg.Wait(); close(out) }()
	go func() { p.errc <- ix.commit(ctx, out) }()
	return p
}

// expect adds a file that will be fed to the progress totals.
func (p *hashPipeline) expect(size int64) {
	p.counted++
	p.countedBytes += size
	p.ix.filesTotal.Add(1)
	p.ix.bytesTotal.Add(size)
}

// feed queues a file; false if ctx was cancelled.
func (p *hashPipeline) feed(ctx context.Context, w walked) bool {
	p.ix.filesTotal.Add(max(p.fed+1, p.counted) - max(p.fed, p.counted))
	p.ix.bytesTotal.Add(max(p.fedBytes+w.stat.Size, p.countedBytes) - max(p.fedBytes, p.countedBytes))
	p.fed++
	p.fedBytes += w.stat.Size
	select {
	case p.in <- w:
		return true
	case <-ctx.Done():
		return false
	}
}

// finish waits for queued files to be hashed and committed.
func (p *hashPipeline) finish() error {
	p.ix.filesTotal.Add(-max(0, p.counted-p.fed))
	p.ix.bytesTotal.Add(-max(0, p.countedBytes-p.fedBytes))
	close(p.in)
	return <-p.errc
}

// commit writes hashed files in batches until out is closed.
func (ix *Indexer) commit(ctx context.Context, out <-chan store.IndexedFile) error {
	var batch []store.IndexedFile
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		rev, err := ix.opts.Store.PutFiles(context.WithoutCancel(ctx), batch)
		batch = batch[:0]
		if err != nil {
			return err
		}
		ix.publish(rev)
		return nil
	}
	tick := time.NewTicker(batchDelay)
	defer tick.Stop()
	var ferr error
	for {
		select {
		case f, ok := <-out:
			if !ok {
				if err := flush(); err != nil && ferr == nil {
					ferr = err
				}
				return ferr
			}
			batch = append(batch, f)
			if len(batch) >= batchFiles {
				if err := flush(); err != nil && ferr == nil {
					ferr = err
				}
			}
		case <-tick.C:
			if err := flush(); err != nil && ferr == nil {
				ferr = err
			}
		}
	}
}

// hashOne hashes a file, retrying if it changes underneath us. ok is false
// if it couldn't be hashed (vanished, unreadable, still being written,
// cancelled).
func (ix *Indexer) hashOne(ctx context.Context, h *hasher, sem chan struct{}, sh store.Share, w walked) (store.IndexedFile, bool) {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return store.IndexedFile{}, false
	}
	ix.mu.Lock()
	ix.hashing++
	ix.current = w.abs
	if ix.started.IsZero() {
		ix.started = time.Now() // the speed covers hashing, not counting
	}
	ix.mu.Unlock()
	defer func() {
		ix.mu.Lock()
		ix.hashing--
		if ix.current == w.abs {
			ix.current = ""
		}
		ix.mu.Unlock()
		<-sem
		ix.filesDone.Add(1)
	}()

	st := w.stat
	for attempt := 0; attempt < maxRetries; attempt++ {
		if st.Size > MaxFileSize {
			ix.opts.Log.Info("file too large to share, skipped", "path", w.abs, "size", st.Size)
			return store.IndexedFile{}, false
		}
		root, chunks, err := h.hashFile(ctx, w.abs, st.Size)
		if ctx.Err() != nil {
			return store.IndexedFile{}, false
		}
		info, serr := os.Stat(w.abs)
		if serr != nil {
			return store.IndexedFile{}, false // gone; the next scan removes it
		}
		after := statOf(info)
		if err == nil && after == st {
			return store.IndexedFile{
				ShareID: sh.ID, RelPath: w.rel, Size: st.Size, MtimeNs: st.MtimeNs, FileID: st.FileID,
				RootHash: root, ChunkHashes: chunks,
			}, true
		}
		if err != nil && !errors.Is(err, ErrChanged) {
			ix.opts.Log.Debug("hash failed", "path", w.abs, "err", err)
			ix.errCount.Add(1)
			return store.IndexedFile{}, false
		}
		if ix.unsettled(w.abs, after) {
			break
		}
		// Changed while hashing: account for the new size and try again.
		ix.bytesTotal.Add(after.Size)
		st = after
	}
	ix.opts.Log.Debug("file is still being written, hashing it later", "path", w.abs)
	ix.postpone(sh.ID, w)
	return store.IndexedFile{}, false
}

// AddFile records a file whose hashes we already know (a finished
// download) without reading it. It does nothing, and returns false, if a
// scan wouldn't index the file: an ignored or hidden name, or a folder on
// the way that's ignored, hidden, excluded or a symlink.
func (ix *Indexer) AddFile(ctx context.Context, sh store.Share, relPath string, root, chunks []byte) (bool, error) {
	dir := store.ParentDir(relPath)
	if ix.ignored(path.Base(relPath)) || !ix.indexable(sh.Path, dir) || ix.privateIn(sh.Path).excludesFiles(dir) {
		return false, nil
	}
	info, err := os.Lstat(filepath.Join(sh.Path, filepath.FromSlash(relPath)))
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || systemHidden(info) || info.Size() > MaxFileSize {
		return false, nil
	}
	if chunks == nil {
		chunks = []byte{} // an empty file
	}
	st := statOf(info)
	rev, err := ix.opts.Store.PutFiles(ctx, []store.IndexedFile{{ShareID: sh.ID, RelPath: relPath, Size: st.Size,
		MtimeNs: st.MtimeNs, FileID: st.FileID, RootHash: root, ChunkHashes: chunks}})
	if err != nil {
		return false, err
	}
	ix.publish(rev)
	return true, nil
}
