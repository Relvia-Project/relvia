// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows && !darwin

package index

import (
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/fsnotify/fsnotify"
)

// notifyBackend watches folders one by one with fsnotify (inotify on
// Linux, which has no recursive watches).
type notifyBackend struct {
	log    *slog.Logger
	fw     *fsnotify.Watcher
	ev     chan event
	mu     sync.Mutex
	dirs   map[string]int64 // watched folder → share ID
	budget int              // most folders to watch
	over   map[int64]string // shares not watched, and why
}

// defaultWatchBudget is used where the system limit can't be read.
const defaultWatchBudget = 4096

func newBackend(log *slog.Logger, maxWatches int) (backend, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	budget := maxWatches
	if budget <= 0 {
		// Leave half of the per-user limit to other programs.
		budget = defaultWatchBudget
		if lim := systemWatchLimit(); lim > 0 {
			budget = lim / 2
		}
	}
	b := &notifyBackend{log: log, fw: fw, ev: make(chan event, 256), dirs: map[string]int64{},
		budget: budget, over: map[int64]string{}}
	go b.pump()
	return b, nil
}

func (b *notifyBackend) addShare(int64, string) {}

func (b *notifyBackend) addDir(id int64, dir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over[id] != "" {
		return
	}
	if _, ok := b.dirs[dir]; ok {
		return
	}
	if len(b.dirs) >= b.budget {
		b.drop(id, WatchTooManyFolders, "share has too many folders to watch; changes are found by rescans",
			"budget", b.budget)
		return
	}
	if err := b.fw.Add(dir); err != nil {
		if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EMFILE) {
			// The per-user limit is used up (by us and other programs).
			b.drop(id, WatchTooManyFolders, "system watch limit reached; changes in this share are found by rescans",
				"err", err)
		} else {
			b.log.Debug("can't watch folder", "dir", dir, "err", err)
		}
		return
	}
	b.dirs[dir] = id
}

// drop stops watching a share entirely (a partly watched share would miss
// changes silently). Called with b.mu held.
func (b *notifyBackend) drop(id int64, state, msg string, args ...any) {
	b.over[id] = state
	n := 0
	for d, sid := range b.dirs {
		if sid == id {
			b.fw.Remove(d)
			delete(b.dirs, d)
			n++
		}
	}
	b.log.Warn(msg, append([]any{"share", id, "watchesFreed", n}, args...)...)
}

func (b *notifyBackend) state(id int64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.over[id]
}

func (b *notifyBackend) removeShare(id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.over, id)
	for d, sid := range b.dirs {
		if sid == id {
			b.fw.Remove(d)
			delete(b.dirs, d)
		}
	}
}

func (b *notifyBackend) events() <-chan event { return b.ev }

func (b *notifyBackend) close() { b.fw.Close() }

// pump translates fsnotify events until the watcher is closed.
func (b *notifyBackend) pump() {
	defer close(b.ev)
	for {
		select {
		case err, ok := <-b.fw.Errors:
			if !ok {
				return
			}
			// Usually a queue overflow: rescan every watched share.
			b.log.Warn("filesystem watcher error; rescanning shares", "err", err)
			b.mu.Lock()
			ids := map[int64]bool{}
			for _, id := range b.dirs {
				ids[id] = true
			}
			b.mu.Unlock()
			for id := range ids {
				b.ev <- event{shareID: id, overflow: true}
			}
		case e, ok := <-b.fw.Events:
			if !ok {
				return
			}
			if e.Op == fsnotify.Chmod {
				continue
			}
			removed := e.Op&(fsnotify.Remove|fsnotify.Rename) != 0
			b.mu.Lock()
			id, ok := b.dirs[filepath.Dir(e.Name)]
			if removed {
				if _, watched := b.dirs[e.Name]; watched {
					b.fw.Remove(e.Name)
					delete(b.dirs, e.Name)
				}
			}
			b.mu.Unlock()
			if ok {
				b.ev <- event{shareID: id, path: e.Name, removed: removed}
			}
		}
	}
}
