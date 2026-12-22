// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// settling makes files of 1000 bytes and up count as big.
func settling(e *env, wait time.Duration) {
	e.ix.settleSize = 1000
	e.ix.settleTime = wait
}

func (e *env) hashedBytes() int64 { return e.ix.Status().BytesDone }

func (e *env) waitFor(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A big file isn't read while it's being written, however often its folder
// is scanned; once it's left alone it's indexed without another scan being
// asked for.
func TestBigFileWaitsUntilWritten(t *testing.T) {
	e := newEnv(t)
	settling(e, 2*time.Second)
	e.write("small.txt", "small")
	p := filepath.Join(e.sh.Path, "sub", "film.mkv")
	e.write("sub/film.mkv", "")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := f.WriteString(strings.Repeat("x", 1000)); err != nil {
			t.Fatal(err)
		}
		e.scan("")
		if n := e.hashedBytes(); n > int64(len("small")) {
			t.Fatalf("read %d bytes while the file was being written", n)
		}
	}
	f.Close()
	files := e.files()
	if _, ok := files["small.txt"]; !ok || len(files) != 1 {
		t.Fatalf("indexed %v, want small.txt only", files)
	}
	e.waitFor("the film to be indexed", func() bool { return e.files()["sub/film.mkv"].Size == 5000 })
}

// An old modification time doesn't fool it when the watcher sees writes.
func TestTouchedFileWaits(t *testing.T) {
	e := newEnv(t)
	settling(e, time.Second)
	e.write("film.mkv", strings.Repeat("x", 2000))
	p := filepath.Join(e.sh.Path, "film.mkv")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	e.ix.Touched(p)
	e.scan("")
	if files := e.files(); len(files) != 0 {
		t.Fatalf("indexed %v right after a write", files)
	}
	e.waitFor("the film to be indexed", func() bool { return e.files()["film.mkv"].Size == 2000 })

	// One nobody is writing is indexed right away.
	e.write("older.mkv", strings.Repeat("y", 2000))
	if err := os.Chtimes(filepath.Join(e.sh.Path, "older.mkv"), old, old); err != nil {
		t.Fatal(err)
	}
	e.scan("")
	if _, ok := e.files()["older.mkv"]; !ok {
		t.Fatal("a file that isn't being written had to wait")
	}
}

// Rewriting an indexed file keeps its entry until the new content is hashed.
func TestRewrittenFileKeepsItsEntry(t *testing.T) {
	e := newEnv(t)
	settling(e, time.Second)
	e.ix.settleSize = 1 << 40
	e.write("film.mkv", strings.Repeat("x", 2000))
	e.scan("")
	e.ix.settleSize = 1000
	e.write("film.mkv", strings.Repeat("y", 3000))
	e.scan("")
	if got := e.files()["film.mkv"].Size; got != 2000 {
		t.Fatalf("size %d in the index, want the old 2000", got)
	}
	e.waitFor("the new content to be indexed", func() bool { return e.files()["film.mkv"].Size == 3000 })
}

// A postponed file in a share that's removed meanwhile is forgotten.
func TestPostponedFileOfRemovedShare(t *testing.T) {
	e := newEnv(t)
	settling(e, 200*time.Millisecond)
	e.write("film.mkv", strings.Repeat("x", 2000))
	e.scan("")
	e.ix.Forget(e.sh.ID)
	e.waitFor("the file to be dropped", func() bool {
		e.ix.mu.Lock()
		defer e.ix.mu.Unlock()
		return len(e.ix.postponed) == 0
	})
	e.ix.mu.Lock()
	jobs := len(e.ix.jobs)
	e.ix.mu.Unlock()
	if jobs != 0 || len(e.files()) != 0 {
		t.Fatal("a removed share was scanned")
	}
}
