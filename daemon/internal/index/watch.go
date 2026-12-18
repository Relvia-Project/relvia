// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"git.drakia.xyz/Relvia/slop/daemon/internal/store"
)

const (
	watchQuiet   = 2 * time.Second  // scan once events stop for this long
	watchMaxWait = 10 * time.Second // or after this long regardless
	watchMaxDirs = 64               // more pending dirs than this: rescan the share
)

// Watcher follows filesystem events in shares and queues scans of the
// directories that changed. Directories are added as scans walk them
// (Options.OnDir), since inotify watches aren't recursive.
type Watcher struct {
	ix     *Indexer
	share  func(id int64) (store.Share, bool)
	fw     *fsnotify.Watcher
	mu     sync.Mutex
	dirs   map[string]int64 // watched dir → share ID
	warned bool
}

// NewWatcher creates a watcher. share looks up a share's current settings.
// If the OS watcher can't be created, the returned Watcher does nothing
// (periodic rescans still catch changes).
func NewWatcher(ix *Indexer, share func(id int64) (store.Share, bool)) *Watcher {
	w := &Watcher{ix: ix, share: share, dirs: map[string]int64{}}
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		ix.opts.Log.Warn("filesystem watcher unavailable; relying on periodic rescans", "err", err)
		return w
	}
	w.fw = fw
	return w
}

// Add watches a directory of a share.
func (w *Watcher) Add(shareID int64, dir string) {
	if w.fw == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.dirs[dir]; ok {
		return
	}
	if err := w.fw.Add(dir); err != nil {
		if !w.warned {
			w.warned = true
			w.ix.opts.Log.Warn("can't watch some folders; changes there are found by periodic rescans",
				"dir", dir, "err", err)
		}
		return
	}
	w.dirs[dir] = shareID
}

// RemoveShare stops watching a share's directories.
func (w *Watcher) RemoveShare(shareID int64) {
	if w.fw == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for d, id := range w.dirs {
		if id == shareID {
			w.fw.Remove(d)
			delete(w.dirs, d)
		}
	}
}

// Run delivers events until ctx is cancelled, then closes the watcher.
func (w *Watcher) Run(ctx context.Context) {
	if w.fw == nil {
		return
	}
	defer w.fw.Close()
	pending := map[int64]map[string]bool{}
	var first time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case err, ok := <-w.fw.Errors:
			if !ok {
				return
			}
			// Usually a queue overflow: rescan everything watched.
			w.ix.opts.Log.Warn("filesystem watcher error; rescanning shares", "err", err)
			w.mu.Lock()
			for _, id := range w.dirs {
				if pending[id] == nil {
					pending[id] = map[string]bool{}
				}
				pending[id][""] = true
			}
			w.mu.Unlock()
			timer.Reset(watchQuiet)
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			if ev.Op == fsnotify.Chmod || w.ix.ignored(filepath.Base(ev.Name)) {
				continue
			}
			id, rel, ok := w.locate(ev.Name)
			if !ok {
				continue
			}
			if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				w.mu.Lock()
				if _, watched := w.dirs[ev.Name]; watched {
					w.fw.Remove(ev.Name)
					delete(w.dirs, ev.Name)
				}
				w.mu.Unlock()
			}
			if pending[id] == nil {
				pending[id] = map[string]bool{}
			}
			pending[id][rel] = true
			if len(pending) == 1 && len(pending[id]) == 1 {
				first = time.Now()
			}
			wait := watchQuiet
			if left := watchMaxWait - time.Since(first); left < wait {
				wait = max(left, 0)
			}
			timer.Reset(wait)
		case <-timer.C:
			for id, dirs := range pending {
				sh, ok := w.share(id)
				if !ok {
					continue
				}
				if dirs[""] || len(dirs) > watchMaxDirs {
					w.ix.Scan(sh, "")
					continue
				}
				for d := range dirs {
					w.ix.Scan(sh, d)
				}
			}
			pending = map[int64]map[string]bool{}
		}
	}
}

// locate maps an event path to its share and the '/'-separated directory
// (relative to the share root) that should be rescanned: the parent of the
// changed entry.
func (w *Watcher) locate(p string) (int64, string, bool) {
	parent := filepath.Dir(p)
	w.mu.Lock()
	id, ok := w.dirs[parent]
	w.mu.Unlock()
	if !ok {
		return 0, "", false
	}
	sh, ok := w.share(id)
	if !ok {
		return 0, "", false
	}
	rel, err := filepath.Rel(sh.Path, parent)
	if err != nil || strings.HasPrefix(rel, "..") {
		return 0, "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		rel = ""
	}
	return id, rel, true
}
