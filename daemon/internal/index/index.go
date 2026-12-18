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

	"git.drakia.xyz/Relvia/slop/daemon/internal/store"
)

// DefaultIgnore lists name patterns (path.Match syntax, case-insensitive)
// that are never shared. Dotfiles and files with the OS hidden or system
// attribute are skipped as well.
var DefaultIgnore = []string{
	"*.part", "*.relvia-part", "*.tmp", "*.crdownload", "~$*",
	"thumbs.db", "desktop.ini", "$recycle.bin", "system volume information",
}

// DefaultThreads is the per-volume file concurrency when a share doesn't set
// one. Reads within a file are sequential, so 2 keeps spinning disks from
// thrashing while still overlapping I/O and hashing on SSDs.
const DefaultThreads = 2

// Store is the part of *store.Store the indexer uses.
type Store interface {
	ShareFileStats(ctx context.Context, shareID int64) (map[string]store.FileStat, error)
	PutFiles(ctx context.Context, files []store.IndexedFile) (int64, error)
	RemoveFiles(ctx context.Context, shareID int64, relPaths []string) (int64, error)
}

// Options configure an Indexer.
type Options struct {
	Store  Store
	Log    *slog.Logger
	Ignore []string // extra patterns on top of DefaultIgnore
	// OnPublish is called after files are added or removed, with the new
	// index revision.
	OnPublish func(rev int64)
	// OnDir, if set, is called for every directory a scan walks (absolute
	// path, the share root included), so a watcher can follow it.
	OnDir func(shareID int64, dir string)
	// NoLowPriority keeps hashing threads at normal priority (tests).
	NoLowPriority bool
}

// Status is a snapshot of indexing progress. Counters cover the current
// burst of activity and reset when the indexer goes idle and starts again.
type Status struct {
	State       string // idle, scanning, hashing or paused
	FilesTotal  int64  // files queued for hashing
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
	opts   Options
	ignore []string
	gate   *gate
	ctx    context.Context

	mu      sync.Mutex
	jobs    map[int64]*shareJob
	vols    map[string]chan struct{}
	errs    map[int64]string
	current string
	started time.Time
	active  int // running share jobs
	hashing int // files being hashed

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
	}
	for _, p := range append(append([]string{}, DefaultIgnore...), opts.Ignore...) {
		ix.ignore = append(ix.ignore, strings.ToLower(p))
	}
	return ix
}

// Scan queues a scan of subdir ('/'-separated, relative; "" for all) of a
// share. Requests for a share that's already scanning are merged and run
// when the current scan ends.
func (ix *Indexer) Scan(sh store.Share, subdir string) {
	subdir = strings.Trim(path.Clean("/"+subdir), "/")
	ix.mu.Lock()
	defer ix.mu.Unlock()
	j := ix.jobs[sh.ID]
	if j == nil {
		j = &shareJob{pending: map[string]bool{}}
		ix.jobs[sh.ID] = j
	}
	j.share = sh
	j.pending[subdir] = true
	if j.running {
		return
	}
	j.running = true
	ctx, cancel := context.WithCancel(ix.ctx)
	j.cancel = cancel
	if ix.active == 0 {
		ix.resetCounters()
	}
	ix.active++
	go ix.runJob(ctx, sh.ID, j)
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
	if el := time.Since(ix.started).Seconds(); ix.active > 0 && el > 0.5 {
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
	ix.started = time.Now()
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
	for _, p := range ix.ignore {
		if ok, _ := path.Match(p, lower); ok {
			return true
		}
	}
	return false
}

func statOf(info fs.FileInfo) store.FileStat {
	return store.FileStat{Size: info.Size(), MtimeNs: info.ModTime().UnixNano(), FileID: fileID(info)}
}

// scan brings the index for one subdirectory of a share up to date.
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

	found := map[string]walked{}
	var failedDirs []string
	walkRoot := filepath.Join(sh.Path, filepath.FromSlash(subdir))
	err = filepath.WalkDir(walkRoot, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, rerr := filepath.Rel(sh.Path, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // the subdir (or an entry) vanished: its files are removed
			}
			ix.opts.Log.Debug("walk error", "path", p, "err", err)
			failedDirs = append(failedDirs, rel)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == walkRoot {
			if ix.opts.OnDir != nil && d.IsDir() {
				ix.opts.OnDir(sh.ID, p)
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || ix.ignored(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if systemHidden(info) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if ix.opts.OnDir != nil {
				ix.opts.OnDir(sh.ID, p)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		found[rel] = walked{rel: rel, abs: p, stat: statOf(info)}
		return nil
	})
	if err != nil {
		return err
	}

	cached, err := ix.opts.Store.ShareFileStats(ctx, sh.ID)
	if err != nil {
		return err
	}
	under := func(rel, dir string) bool {
		return dir == "" || rel == dir || strings.HasPrefix(rel, dir+"/")
	}
	var removed []string
	for rel := range cached {
		if !under(rel, subdir) {
			continue
		}
		if _, ok := found[rel]; ok {
			continue
		}
		keep := false
		for _, fd := range failedDirs {
			if under(rel, fd) {
				keep = true
				break
			}
		}
		if !keep {
			removed = append(removed, rel)
		}
	}
	if len(removed) > 0 {
		rev, err := ix.opts.Store.RemoveFiles(ctx, sh.ID, removed)
		if err != nil {
			return err
		}
		ix.publish(rev)
	}

	var todo []walked
	for rel, w := range found {
		if c, ok := cached[rel]; !ok || c != w.stat {
			todo = append(todo, w)
			ix.filesTotal.Add(1)
			ix.bytesTotal.Add(w.stat.Size)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	return ix.hashAll(ctx, sh, rootInfo, todo)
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

func (ix *Indexer) hashAll(ctx context.Context, sh store.Share, rootInfo fs.FileInfo, todo []walked) error {
	sem := ix.volume(sh, rootInfo)
	threads := cap(sem)
	cpu := max(1, runtime.NumCPU()/threads)
	h := newHasher(cpu, ix.gate, func(n int64) { ix.bytesDone.Add(n) })

	in := make(chan walked)
	out := make(chan store.IndexedFile)
	var wg sync.WaitGroup
	for range threads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !ix.opts.NoLowPriority {
				lowerThreadPriority()
			}
			for w := range in {
				if f, ok := ix.hashOne(ctx, h, sem, sh, w); ok {
					select {
					case out <- f:
					case <-ctx.Done():
					}
				}
			}
		}()
	}
	go func() {
		defer close(in)
		for _, w := range todo {
			select {
			case in <- w:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(out) }()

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
				if err := flush(); err != nil {
					return err
				}
				if ferr != nil {
					return ferr
				}
				return ctx.Err()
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
// if it couldn't be hashed (vanished, unreadable, kept changing, cancelled).
func (ix *Indexer) hashOne(ctx context.Context, h *hasher, sem chan struct{}, sh store.Share, w walked) (store.IndexedFile, bool) {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return store.IndexedFile{}, false
	}
	ix.mu.Lock()
	ix.hashing++
	ix.current = w.abs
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
		// Changed while hashing: account for the new size and try again.
		ix.bytesTotal.Add(after.Size)
		st = after
	}
	ix.opts.Log.Debug("file keeps changing, skipped for now", "path", w.abs)
	return store.IndexedFile{}, false
}
