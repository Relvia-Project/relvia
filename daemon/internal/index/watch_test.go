// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// fakeBackend reports the events a test sends.
type fakeBackend chan event

func (fakeBackend) addShare(int64, string) {}
func (fakeBackend) removeShare(int64)      {}
func (fakeBackend) addDir(int64, string)   {}
func (fakeBackend) state(int64) string     { return "" }
func (b fakeBackend) events() <-chan event { return b }
func (fakeBackend) close()                 {}

// Changes that keep coming in one folder don't put its scan off for as long
// as they last.
func TestWatcherScansDuringSteadyChanges(t *testing.T) {
	e := newEnv(t)
	e.write("photos/1.jpg", "photo")
	b := make(fakeBackend)
	w := &Watcher{
		ix:      e.ix,
		share:   func(int64) (store.Share, bool) { sh := e.sh; sh.Watch = true; return sh, true },
		b:       b,
		quiet:   2 * time.Second,
		maxWait: 300 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// Far more often than the quiet time, so that never passes.
	for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		b <- event{shareID: e.sh.ID, path: filepath.Join(e.sh.Path, "photos", "1.jpg")}
		if _, ok := e.files()["photos/1.jpg"]; ok {
			return
		}
	}
	t.Fatal("the folder wasn't scanned while it kept changing")
}
