// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// winBackend watches each share with one recursive ReadDirectoryChangesW
// handle on its root, so the number of folders doesn't matter and no
// handles are held open on subfolders (which would stop users renaming or
// deleting them).
type winBackend struct {
	log    *slog.Logger
	ev     chan event
	mu     sync.Mutex
	shares map[int64]*winShare
}

type winShare struct {
	stop   windows.Handle // manual-reset event, set to stop watching
	done   chan struct{}
	failed atomic.Bool // the last attempt to watch failed
	read   *winRead
}

// winRead is what an overlapped ReadDirectoryChangesW writes into. It
// must stay put until the read completes or is cancelled, so it lives on
// the heap (which doesn't move), held by its share: on a goroutine's stack
// it moves when the stack grows, and the kernel then writes the change
// records over whatever took its old place.
type winRead struct {
	ov  windows.Overlapped
	buf [winBufSize / 8]uint64 // DWORD-aligned, as the call requires
}

const (
	winBufSize    = 64 * 1024 // also the limit for watching over SMB
	winRetryDelay = time.Minute
	winFilter     = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE
)

var errStopped = errors.New("watch stopped")

func newBackend(log *slog.Logger, _ int) (backend, error) {
	return &winBackend{log: log, ev: make(chan event, 256), shares: map[int64]*winShare{}}, nil
}

func (b *winBackend) addShare(id int64, root string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.shares[id]; ok {
		return
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		b.log.Warn("can't watch share", "path", root, "err", err)
		return
	}
	s := &winShare{stop: stop, done: make(chan struct{}), read: new(winRead)}
	b.shares[id] = s
	go b.run(id, root, s)
}

func (b *winBackend) addDir(int64, string) {}

func (b *winBackend) removeShare(id int64) {
	b.mu.Lock()
	s := b.shares[id]
	delete(b.shares, id)
	b.mu.Unlock()
	if s != nil {
		windows.SetEvent(s.stop)
		<-s.done
		windows.CloseHandle(s.stop)
	}
}

func (b *winBackend) events() <-chan event { return b.ev }

func (b *winBackend) state(id int64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.shares[id]; s != nil && s.failed.Load() {
		return WatchUnavailable
	}
	return ""
}

func (b *winBackend) close() {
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
func (b *winBackend) send(s *winShare, ev event) bool {
	for {
		select {
		case b.ev <- ev:
			return true
		case <-time.After(100 * time.Millisecond):
			if r, _ := windows.WaitForSingleObject(s.stop, 0); r == windows.WAIT_OBJECT_0 {
				return false
			}
		}
	}
}

// run watches a share until stopped, reopening the root after errors (a
// drive or NAS going away) and asking for a full rescan when it comes back.
func (b *winBackend) run(id int64, root string, s *winShare) {
	defer close(s.done)
	reopened := false
	for {
		err := b.watch(id, root, s, reopened)
		if errors.Is(err, errStopped) {
			return
		}
		b.log.Debug("share watch interrupted; retrying", "path", root, "err", err)
		s.failed.Store(true)
		reopened = true
		if r, _ := windows.WaitForSingleObject(s.stop, uint32(winRetryDelay/time.Millisecond)); r == windows.WAIT_OBJECT_0 {
			return
		}
	}
}

func (b *winBackend) watch(id int64, root string, s *winShare, rescan bool) error {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	done, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(done)
	s.failed.Store(false)
	if rescan && !b.send(s, event{shareID: id, overflow: true}) {
		return errStopped
	}

	rd := s.read
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&rd.buf[0])), winBufSize)
	ov := &rd.ov
	for {
		*ov = windows.Overlapped{HEvent: done}
		windows.ResetEvent(done)
		if err := windows.ReadDirectoryChanges(h, &buf[0], winBufSize, true, winFilter, nil, ov, 0); err != nil {
			return err
		}
		r, err := windows.WaitForMultipleObjects([]windows.Handle{done, s.stop}, false, windows.INFINITE)
		var n uint32
		if err != nil || r == windows.WAIT_OBJECT_0+1 {
			// Don't leave the read pending: the next one reuses its buffer.
			windows.CancelIoEx(h, ov)
			windows.GetOverlappedResult(h, ov, &n, true)
			if err != nil {
				return err
			}
			return errStopped
		}
		if err := windows.GetOverlappedResult(h, ov, &n, false); err != nil {
			if errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) {
				n = 0 // too many changes: treat as an overflow
			} else {
				return err
			}
		}
		if n == 0 {
			if !b.send(s, event{shareID: id, overflow: true}) {
				return errStopped
			}
			continue
		}
		for off := uint32(0); ; {
			info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off]))
			name := windows.UTF16ToString(unsafe.Slice(&info.FileName, info.FileNameLength/2))
			removed := info.Action == windows.FILE_ACTION_REMOVED || info.Action == windows.FILE_ACTION_RENAMED_OLD_NAME
			if !b.send(s, event{shareID: id, path: filepath.Join(root, name), removed: removed}) {
				return errStopped
			}
			if info.NextEntryOffset == 0 {
				break
			}
			off += info.NextEntryOffset
		}
	}
}
