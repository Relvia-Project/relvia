// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo

package index

/*
#cgo LDFLAGS: -framework CoreServices
#include <limits.h>
#include <stdlib.h>
#include "fsevents_darwin.h"
*/
import "C"

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/cgo"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// macBackend watches each share with one recursive FSEvents stream. The
// alternative, kqueue (what fsnotify uses on macOS), needs an open file for
// every file in the watched folders, and the daemon would run out of them.
//
// This is the daemon's only cgo code, as FSEvents has no other interface.
// Without cgo, watch_darwin_nocgo.go takes its place.
type macBackend struct {
	log    *slog.Logger
	ev     chan event
	retry  time.Duration // between attempts to watch a share that's gone
	mu     sync.Mutex
	shares map[int64]*macShare
}

type macShare struct {
	stop   chan struct{} // closed to stop watching
	done   chan struct{}
	failed atomic.Bool // the last attempt to watch failed
}

// macStream is what the callback of one FSEvents stream needs.
type macStream struct {
	b    *macBackend
	s    *macShare
	id   int64
	root string        // the share's path, as configured
	real string        // the same folder as FSEvents spells it
	gone chan struct{} // gets a value when the root was moved, deleted or unmounted
}

const macRetryDelay = time.Minute

// Event flags, from FSEvents.h.
const (
	fseMustScanSubDirs = 0x00000001 // events were lost or merged
	fseRootChanged     = 0x00000020
	fseItemCreated     = 0x00000100
	fseItemRemoved     = 0x00000200
	fseItemRenamed     = 0x00000800
	fseItemModified    = 0x00001000
	fseItemCloned      = 0x00400000

	// What the index cares about: not permissions, owners, Finder
	// information or extended attributes (Spotlight and others set those).
	fseContent = fseItemCreated | fseItemRemoved | fseItemRenamed | fseItemModified | fseItemCloned
)

func newBackend(log *slog.Logger, _ int) (backend, error) {
	return &macBackend{log: log, ev: make(chan event, 256), retry: macRetryDelay, shares: map[int64]*macShare{}}, nil
}

func (b *macBackend) addShare(id int64, root string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.shares[id]; ok {
		return
	}
	s := &macShare{stop: make(chan struct{}), done: make(chan struct{})}
	b.shares[id] = s
	go b.run(id, root, s)
}

func (b *macBackend) addDir(int64, string) {}

func (b *macBackend) removeShare(id int64) {
	b.mu.Lock()
	s := b.shares[id]
	delete(b.shares, id)
	b.mu.Unlock()
	if s != nil {
		close(s.stop)
		<-s.done
	}
}

func (b *macBackend) events() <-chan event { return b.ev }

func (b *macBackend) state(id int64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.shares[id]; s != nil && s.failed.Load() {
		return WatchUnavailable
	}
	return ""
}

func (b *macBackend) close() {
	b.mu.Lock()
	ids := make([]int64, 0, len(b.shares))
	for id := range b.shares {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		b.removeShare(id)
	}
}

// send delivers an event unless the share is being stopped.
func (b *macBackend) send(s *macShare, ev event) bool {
	select {
	case b.ev <- ev:
		return true
	case <-s.stop:
		return false
	}
}

// run watches a share until stopped. When its root goes away (a drive
// unmounted, the folder renamed) it waits for it to come back, and then
// asks for a full rescan.
func (b *macBackend) run(id int64, root string, s *macShare) {
	defer close(s.done)
	for rescan := false; ; rescan = true {
		err := b.watch(id, root, s, rescan)
		if err == nil {
			select {
			case <-s.stop:
				return
			default:
				continue // the root changed: look again right away
			}
		}
		b.log.Debug("can't watch share; retrying", "path", root, "err", err)
		s.failed.Store(true)
		select {
		case <-s.stop:
			return
		case <-time.After(b.retry):
		}
	}
}

// watch follows a share until it's stopped or its root changes (both nil),
// or fails.
func (b *macBackend) watch(id int64, root string, s *macShare, rescan bool) error {
	real, err := realDir(root)
	if err != nil {
		return err
	}
	st := &macStream{b: b, s: s, id: id, root: root, real: real, gone: make(chan struct{}, 1)}
	h := cgo.NewHandle(st)
	defer h.Delete()
	path := C.CString(real)
	defer C.free(unsafe.Pointer(path))
	w := C.relvia_fsevents_start(path, C.uintptr_t(h))
	if w == nil {
		return errors.New("can't start an FSEvents stream")
	}
	defer C.relvia_fsevents_stop(w)
	s.failed.Store(false)
	if rescan && !b.send(s, event{shareID: id, overflow: true}) {
		return nil
	}
	select {
	case <-s.stop:
	case <-st.gone:
	}
	return nil
}

// realDir returns a folder's path as FSEvents reports it: /var/x is
// /private/var/x there, and letter case is as on disk.
func realDir(path string) (string, error) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	buf := make([]C.char, C.PATH_MAX)
	if e := C.relvia_real_dir(p, &buf[0]); e != 0 {
		return "", &os.PathError{Op: "open", Path: path, Err: syscall.Errno(e)}
	}
	return C.GoString(&buf[0]), nil
}

// goFSEvents gets a batch of changes, on the stream's dispatch queue. While
// it waits for a busy Watcher, FSEvents collects events, and says so if it
// has to drop some.
//
//export goFSEvents
func goFSEvents(handle C.uintptr_t, n C.size_t, paths **C.char, flags *C.uint32_t) {
	st := cgo.Handle(handle).Value().(*macStream)
	fs := unsafe.Slice(flags, int(n))
	for i, p := range unsafe.Slice(paths, int(n)) {
		if !st.changed(C.GoString(p), uint32(fs[i])) {
			return
		}
	}
}

// changed passes one change on. It returns false once the share is being
// stopped.
func (st *macStream) changed(path string, flags uint32) bool {
	if flags&fseRootChanged != 0 {
		select {
		case st.gone <- struct{}{}:
		default:
		}
		return true
	}
	if flags&fseMustScanSubDirs != 0 {
		return st.b.send(st.s, event{shareID: st.id, overflow: true})
	}
	if flags&fseContent == 0 {
		return true
	}
	rel, ok := strings.CutPrefix(path, strings.TrimSuffix(st.real, "/")+"/")
	if !ok {
		return true // the root itself
	}
	abs := filepath.Join(st.root, rel)
	// The flags add up what happened to a path lately (created and removed
	// and created), and a rename reports the old and new name alike, so
	// only looking tells whether it's there.
	_, err := os.Lstat(abs)
	return st.b.send(st.s, event{shareID: st.id, path: abs, removed: errors.Is(err, os.ErrNotExist)})
}
