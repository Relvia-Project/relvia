// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"os"
	"path"
	"path/filepath"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// A big file that's still being written (copied into a share, say) isn't
// hashed until it has been left alone for a while: every attempt would read
// it from the start, in vain, while the copy needs the same disk.
const (
	settleTime = 10 * time.Second
	settleSize = 64 << 20 // smaller files are hashed right away: reading one again costs little
)

// Touched notes that a watcher saw the file at abs change. That tells what
// its modification time may not: some programs set it to the original's
// while they still write.
func (ix *Indexer) Touched(abs string) {
	now := time.Now()
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if now.Sub(ix.touchedSwept) > ix.settleTime {
		for p, at := range ix.touched {
			if now.Sub(at) > ix.settleTime {
				delete(ix.touched, p)
			}
		}
		ix.touchedSwept = now
	}
	ix.touched[abs] = now
}

// recentlyWritten reports whether a file changed within the settle time.
// A modification time in the future says nothing.
func (ix *Indexer) recentlyWritten(abs string, st store.FileStat) bool {
	if age := time.Since(time.Unix(0, st.MtimeNs)); age >= 0 && age < ix.settleTime {
		return true
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	at, ok := ix.touched[abs]
	return ok && time.Since(at) < ix.settleTime
}

// unsettled reports whether to leave hashing a file for later.
func (ix *Indexer) unsettled(abs string, st store.FileStat) bool {
	return st.Size >= ix.settleSize && ix.recentlyWritten(abs, st)
}

// postpone has a file's folder scanned again once the file has been left
// alone for the settle time.
func (ix *Indexer) postpone(shareID int64, w walked) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.postponed[w.abs] {
		return
	}
	ix.postponed[w.abs] = true
	ix.recheckLater(shareID, w)
}

// recheckLater looks at a postponed file after the settle time. Only the
// file: scanning its folder each time would walk everything below it.
func (ix *Indexer) recheckLater(shareID int64, w walked) {
	time.AfterFunc(ix.settleTime, func() {
		if ix.ctx.Err() != nil {
			return
		}
		info, err := os.Stat(w.abs)
		var now store.FileStat
		if err == nil {
			now = statOf(info)
		}
		busy := err == nil && (now != w.stat || ix.recentlyWritten(w.abs, now))

		ix.mu.Lock()
		defer ix.mu.Unlock()
		j := ix.jobs[shareID]
		if j == nil { // the share was removed
			delete(ix.postponed, w.abs)
			return
		}
		if busy {
			w.stat = now
			ix.recheckLater(shareID, w)
			return
		}
		delete(ix.postponed, w.abs)
		dir := path.Dir(filepath.ToSlash(w.rel))
		if dir == "." {
			dir = ""
		}
		ix.scanLocked(j.share, dir)
	})
}
