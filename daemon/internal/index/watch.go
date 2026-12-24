// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

const (
	watchQuiet   = 2 * time.Second  // scan once events stop for this long
	watchMaxWait = 10 * time.Second // or after this long regardless
	watchMaxDirs = 64               // more pending dirs than this: rescan the share
)

// event is a filesystem change reported by a watch backend.
type event struct {
	shareID int64
	path    string // absolute path of the changed entry
	removed bool   // removed or renamed away
	// overflow: events were lost; rescan the whole share.
	overflow bool
}

// backend is an OS-specific change notifier. Recursive backends (Windows, macOS)
// watch a whole share from addShare; per-folder backends (inotify) are
// told about each folder through addDir as scans walk them.
type backend interface {
	addShare(id int64, root string)
	removeShare(id int64)
	addDir(id int64, dir string)
	// state reports why a share isn't watched ("" if it is).
	state(id int64) string
	events() <-chan event
	close()
}

// Watcher follows filesystem events in shares and queues scans of the
// folders that changed.
type Watcher struct {
	ix    *Indexer
	share func(id int64) (store.Share, bool)
	b     backend // nil if no watcher could be created

	quiet, maxWait time.Duration // watchQuiet and watchMaxWait, except in tests
}

// NewWatcher creates a watcher. share looks up a share's current settings.
// If the OS watcher can't be created, the Watcher does nothing (periodic
// rescans still catch changes).
func NewWatcher(ix *Indexer, share func(id int64) (store.Share, bool)) *Watcher {
	w := &Watcher{ix: ix, share: share, quiet: watchQuiet, maxWait: watchMaxWait}
	b, err := newBackend(ix.opts.Log, ix.opts.MaxWatches)
	if err != nil {
		ix.opts.Log.Warn("filesystem watcher unavailable; relying on periodic rescans", "err", err)
		return w
	}
	w.b = b
	return w
}

// AddShare starts watching a share (recursive backends).
func (w *Watcher) AddShare(sh store.Share) {
	if w.b != nil {
		w.b.addShare(sh.ID, sh.Path)
	}
}

// Add watches one folder of a share (per-folder backends); scans call it
// through Options.OnDir.
func (w *Watcher) Add(shareID int64, dir string) {
	if w.b != nil {
		w.b.addDir(shareID, dir)
	}
}

// Watch states of a share.
const (
	WatchActive         = "watching"
	WatchTooManyFolders = "tooManyFolders" // over the watch budget (Linux)
	WatchUnavailable    = "unavailable"    // the OS watcher failed
)

// State returns a share's watch state.
func (w *Watcher) State(shareID int64) string {
	if w.b == nil {
		return WatchUnavailable
	}
	if s := w.b.state(shareID); s != "" {
		return s
	}
	return WatchActive
}

// RemoveShare stops watching a share.
func (w *Watcher) RemoveShare(shareID int64) {
	if w.b != nil {
		w.b.removeShare(shareID)
	}
}

// Run delivers events until ctx is cancelled, then closes the watcher.
func (w *Watcher) Run(ctx context.Context) {
	if w.b == nil {
		return
	}
	defer w.b.close()
	pending := map[int64]map[string]bool{}
	var first time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.b.events():
			if !ok {
				return
			}
			rel := ""
			if !ev.overflow {
				var keep bool
				if rel, keep = w.locate(ev); !keep {
					continue
				}
				if !ev.removed {
					w.ix.Touched(ev.path)
				}
			}
			if len(pending) == 0 {
				first = time.Now()
			}
			if pending[ev.shareID] == nil {
				pending[ev.shareID] = map[string]bool{}
			}
			pending[ev.shareID][rel] = true
			wait := w.quiet
			if left := w.maxWait - time.Since(first); left < wait {
				wait = max(left, 0)
			}
			timer.Reset(wait)
		case <-timer.C:
			for id, dirs := range pending {
				sh, ok := w.share(id)
				if !ok || !sh.Watch {
					continue // removed, or watching was turned off meanwhile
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

// locate maps an event to the '/'-separated folder (relative to the share
// root) to rescan: the parent of the changed entry. keep is false for
// changes the index doesn't care about (ignored names, outside the share).
func (w *Watcher) locate(ev event) (rel string, keep bool) {
	sh, ok := w.share(ev.shareID)
	if !ok {
		return "", false
	}
	r, err := filepath.Rel(sh.Path, ev.path)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(r), "/")
	for _, p := range parts {
		if w.ix.ignored(p) {
			return "", false
		}
	}
	return strings.Join(parts[:len(parts)-1], "/"), true
}
