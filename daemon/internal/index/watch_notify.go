// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package index

import (
	"log/slog"
	"path/filepath"
	"sync"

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
	warned bool
}

func newBackend(log *slog.Logger) (backend, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	b := &notifyBackend{log: log, fw: fw, ev: make(chan event, 256), dirs: map[string]int64{}}
	go b.pump()
	return b, nil
}

func (b *notifyBackend) addShare(int64, string) {}

func (b *notifyBackend) addDir(id int64, dir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.dirs[dir]; ok {
		return
	}
	if err := b.fw.Add(dir); err != nil {
		if !b.warned {
			b.warned = true
			b.log.Warn("can't watch some folders; changes there are found by periodic rescans",
				"dir", dir, "err", err)
		}
		return
	}
	b.dirs[dir] = id
}

func (b *notifyBackend) removeShare(id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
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
