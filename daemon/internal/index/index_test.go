// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeebo/blake3"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

func TestHashFile(t *testing.T) {
	dir := t.TempDir()
	for _, size := range []int{0, 1, ChunkSize - 1, ChunkSize, ChunkSize + 1, 3*ChunkSize + 17} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i * 7)
		}
		p := filepath.Join(dir, "f")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		var want []byte
		for off := 0; off < size; off += ChunkSize {
			sum := blake3.Sum256(data[off:min(off+ChunkSize, size)])
			want = append(want, sum[:]...)
		}
		for _, cpu := range []int{1, 4} {
			var read int64
			h := newHasher(cpu, newGate(), func(n int64) { read += n })
			root, chunks, err := h.hashFile(context.Background(), p, int64(size))
			if err != nil {
				t.Fatalf("size %d: %v", size, err)
			}
			if !bytes.Equal(chunks, want) || read != int64(size) {
				t.Fatalf("size %d cpu %d: chunk hashes differ (read %d)", size, cpu, read)
			}
			if !bytes.Equal(root, RootHash(int64(size), want)) {
				t.Fatalf("size %d: root differs", size)
			}
		}
		// Size mismatch in either direction is reported as a change.
		h := newHasher(2, newGate(), nil)
		if _, _, err := h.hashFile(context.Background(), p, int64(size+1)); err != ErrChanged {
			t.Fatalf("size %d, claimed +1: %v", size, err)
		}
		if size > 0 {
			if _, _, err := h.hashFile(context.Background(), p, int64(size-1)); err != ErrChanged {
				t.Fatalf("size %d, claimed -1: %v", size, err)
			}
		}
	}
}

func TestGate(t *testing.T) {
	g := newGate()
	g.setPaused(true)
	done := make(chan error)
	go func() { done <- g.wait(context.Background()) }()
	select {
	case <-done:
		t.Fatal("wait returned while paused")
	case <-time.After(50 * time.Millisecond):
	}
	g.setPaused(false)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type env struct {
	t    *testing.T
	db   *store.Store
	ix   *Indexer
	sh   store.Share
	revs atomic.Int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root := t.TempDir()
	sh := store.Share{Path: root, Name: "s", AllFriends: true, CreatedAt: time.Now()}
	if sh.ID, err = db.AddShare(context.Background(), sh); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e := &env{t: t, db: db, sh: sh}
	e.ix = New(ctx, Options{Store: db, NoLowPriority: true, OnPublish: func(r int64) { e.revs.Store(r) }})
	return e
}

func (e *env) write(rel string, data string) {
	e.t.Helper()
	p := filepath.Join(e.sh.Path, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// scan runs a scan and waits until the indexer is idle again.
func (e *env) scan(subdir string) {
	e.t.Helper()
	e.ix.Scan(e.sh, subdir)
	deadline := time.Now().Add(10 * time.Second)
	for e.ix.Status().State != "idle" {
		if time.Now().After(deadline) {
			e.t.Fatalf("scan did not finish: %+v", e.ix.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *env) files() map[string]store.FileStat {
	e.t.Helper()
	m, err := e.db.ShareFileStats(context.Background(), e.sh.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func TestScan(t *testing.T) {
	e := newEnv(t)
	e.write("a.txt", "hello")
	e.write("sub/b.txt", "world")
	e.write("sub/deep/c.txt", "!")
	e.write(".hidden", "x")
	e.write(".git/config", "x")
	e.write("movie.mkv.part", "x")
	e.write("Thumbs.db", "x")

	e.scan("")
	got := e.files()
	if len(got) != 3 {
		t.Fatalf("indexed %v", got)
	}
	f, err := e.db.File(context.Background(), e.sh.ID, "sub/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	sum := blake3.Sum256([]byte("world"))
	if !bytes.Equal(f.RootHash, RootHash(5, sum[:])) {
		t.Fatal("wrong root hash")
	}
	st := e.ix.Status()
	if st.FilesDone != 3 || st.BytesDone != 11 {
		t.Fatalf("status after first scan: %+v", st)
	}

	// Unchanged files aren't rehashed.
	rev := e.revs.Load()
	e.scan("")
	if e.revs.Load() != rev || e.ix.Status().FilesDone != 0 {
		t.Fatalf("rescan of unchanged tree did work: %+v", e.ix.Status())
	}

	// Changes, additions and deletions are picked up; a subdir scan only
	// touches its subtree.
	e.write("sub/b.txt", "world, changed")
	e.write("sub/new.txt", "n")
	os.Remove(filepath.Join(e.sh.Path, "sub", "deep", "c.txt"))
	os.Remove(filepath.Join(e.sh.Path, "a.txt"))
	e.scan("sub")
	got = e.files()
	if _, ok := got["a.txt"]; !ok {
		t.Fatal("subdir scan removed a file outside it")
	}
	if _, ok := got["sub/deep/c.txt"]; ok {
		t.Fatal("deleted file still indexed")
	}
	if got["sub/b.txt"].Size != 14 || got["sub/new.txt"].Size != 1 {
		t.Fatalf("changes not indexed: %v", got)
	}
	e.scan("")
	if _, ok := e.files()["a.txt"]; ok {
		t.Fatal("full scan kept a deleted file")
	}
}

func TestMissingRootKeepsIndex(t *testing.T) {
	e := newEnv(t)
	e.write("a.txt", "hello")
	e.scan("")
	real := e.sh.Path
	e.sh.Path = filepath.Join(real, "does-not-exist")
	e.ix.Scan(e.sh, "")
	time.Sleep(50 * time.Millisecond)
	e.scan("")
	if len(e.files()) != 1 {
		t.Fatal("missing share root wiped the index")
	}
	if msg := e.ix.Status().ShareErrors[e.sh.ID]; msg == "" {
		t.Fatal("missing share root not reported")
	}
}

func TestPause(t *testing.T) {
	e := newEnv(t)
	e.write("big.bin", string(make([]byte, 3*ChunkSize)))
	e.ix.Pause()
	e.ix.Scan(e.sh, "")
	time.Sleep(100 * time.Millisecond)
	if st := e.ix.Status(); st.State != "paused" || st.FilesDone != 0 {
		t.Fatalf("paused indexer made progress: %+v", st)
	}
	e.ix.Resume()
	e.scan("")
	if len(e.files()) != 1 {
		t.Fatal("file not indexed after resume")
	}
}

// The totals cover the whole scan before hashing gets far, not just the
// few files queued ahead of the hashers.
func TestScanCountsBeforeHashing(t *testing.T) {
	e := newEnv(t)
	e.write("old.txt", "already indexed")
	e.scan("")
	const n = 40
	for i := range n {
		e.write(filepath.Join("d"+string(rune('a'+i%4)), fmt.Sprintf("f%d.txt", i)), strings.Repeat("x", i))
	}
	want := int64(n * (n - 1) / 2)

	e.ix.Pause()
	e.ix.Scan(e.sh, "")
	deadline := time.Now().Add(10 * time.Second)
	for st := e.ix.Status(); st.FilesTotal != n || st.BytesTotal != want; st = e.ix.Status() {
		if time.Now().After(deadline) {
			t.Fatalf("totals while paused: %+v, want %d files, %d bytes", st, n, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.ix.Resume()
	e.scan("")
	if st := e.ix.Status(); st.FilesDone != n || st.FilesTotal != n || st.BytesDone != want {
		t.Fatalf("status after scan: %+v", st)
	}
	if len(e.files()) != n+1 {
		t.Fatalf("indexed %d files", len(e.files()))
	}
}

func TestScanRemovesVanishedFolders(t *testing.T) {
	e := newEnv(t)
	e.write("keep.txt", "k")
	e.write("gone/a.txt", "a")
	e.write("gone/deeper/b.txt", "b")
	e.write("sub/inner/c.txt", "c")
	e.write("sub/x.txt", "x")
	e.write("later-ignored/d.txt", "d")
	e.scan("")
	if n := len(e.files()); n != 6 {
		t.Fatalf("indexed %d files", n)
	}

	// A whole subtree deleted, seen by a full scan.
	os.RemoveAll(filepath.Join(e.sh.Path, "gone"))
	e.scan("")
	for rel := range e.files() {
		if strings.HasPrefix(rel, "gone/") {
			t.Fatalf("%s survived its folder's deletion", rel)
		}
	}

	// A subfolder deleted, seen by a scan of its parent only.
	os.RemoveAll(filepath.Join(e.sh.Path, "sub", "inner"))
	e.scan("sub")
	if _, ok := e.files()["sub/inner/c.txt"]; ok {
		t.Fatal("subfolder scan kept a deleted subfolder's file")
	}
	if _, ok := e.files()["sub/x.txt"]; !ok {
		t.Fatal("subfolder scan removed a file that still exists")
	}

	// A folder that becomes ignored drops out of the index.
	os.Rename(filepath.Join(e.sh.Path, "later-ignored"), filepath.Join(e.sh.Path, ".later-ignored"))
	e.scan("")
	got := e.files()
	if len(got) != 2 || got["keep.txt"].Size != 1 {
		t.Fatalf("after renames and deletes: %v", got)
	}
}

func TestSubdirScanSkipsIgnoredAncestors(t *testing.T) {
	e := newEnv(t)
	e.write("ok/a.txt", "a")
	e.write(".git/objects/b.txt", "b")
	e.write("Thumbs.db", "x")
	e.scan(".git/objects")
	e.scan("ok")
	got := e.files()
	if len(got) != 1 || got["ok/a.txt"].Size != 1 {
		t.Fatalf("indexed %v", got)
	}
}

// TestOwnFilesNotIndexed: a share holding the daemon's folders (as on a
// NAS with --home /srv/relvia) skips the daemon's own files and its log
// folder, but not other subfolders (where the system service keeps its
// downloads). What was indexed there before goes at the next full scan.
func TestOwnFilesNotIndexed(t *testing.T) {
	e := newEnv(t)
	for p, data := range map[string]string{
		"music/a.mp3":                   "a",
		"relvia/config.toml":            "c",
		"relvia/relvia.db":              "db",
		"relvia/relvia.db-wal":          "wal",
		"relvia/identity-key.pem":       "key",
		"relvia/control-key.pem":        "k",
		"relvia/logs/relviad.log":       "log",
		"relvia/downloads/song.mp3":     "song",
		"backup/identity-key-RLV-X.pem": "old key", // ignored by name anywhere
	} {
		e.write(p, data)
	}
	indexed := func() []string {
		var out []string
		for p := range e.files() {
			out = append(out, p)
		}
		slices.Sort(out)
		return out
	}
	// Without exclusions, only the names are ignored.
	e.scan("")
	if got := indexed(); !slices.Equal(got, []string{"music/a.mp3", "relvia/config.toml",
		"relvia/downloads/song.mp3", "relvia/logs/relviad.log"}) {
		t.Fatalf("indexed %q", got)
	}

	own := filepath.Join(e.sh.Path, "relvia")
	if runtime.GOOS == "windows" {
		own = strings.ToUpper(own) // the same folder
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.ix = New(ctx, Options{Store: e.db, NoLowPriority: true, OwnFiles: []string{own},
		Exclude: []string{filepath.Join(own, "logs")}})
	// Changes there (the daemon's database writes) don't start scans.
	if e.ix.indexable(e.sh.Path, "relvia") || e.ix.indexable(e.sh.Path, "relvia/logs") ||
		!e.ix.indexable(e.sh.Path, "relvia/downloads") {
		t.Fatal("indexable")
	}
	e.scan("")
	if got := indexed(); !slices.Equal(got, []string{"music/a.mp3", "relvia/downloads/song.mp3"}) {
		t.Fatalf("indexed %q", got)
	}
	if ok, err := e.ix.AddFile(ctx, e.sh, "relvia/copy.bin", nil, nil); ok || err != nil {
		t.Fatalf("AddFile in the daemon's folder: %v %v", ok, err)
	}

	// A share of the daemon's folder itself (refused when added, but
	// older ones may exist): only its subfolders.
	sh := store.Share{Path: own, Name: "own", AllFriends: true, CreatedAt: time.Now()}
	var err error
	if sh.ID, err = e.db.AddShare(ctx, sh); err != nil {
		t.Fatal(err)
	}
	e.sh = sh
	e.scan("")
	if got := indexed(); !slices.Equal(got, []string{"downloads/song.mp3"}) {
		t.Fatalf("own folder share indexed %q", got)
	}
}

// afterWait is a Store that holds the first PutFiles until released, and
// fails the test if used once done is set.
type afterWait struct {
	*store.Store
	t        *testing.T
	done     atomic.Bool
	entered  chan struct{} // closed when the first PutFiles starts
	release  chan struct{}
	holdOnce sync.Once
}

func (s *afterWait) check(op string) {
	if s.done.Load() {
		s.t.Errorf("%s after Wait returned", op)
	}
}

func (s *afterWait) DirFileStats(ctx context.Context, id int64, dir string) (map[string]store.FileStat, error) {
	s.check("DirFileStats")
	return s.Store.DirFileStats(ctx, id, dir)
}

func (s *afterWait) IndexedDirs(ctx context.Context, id int64, under string) ([]string, error) {
	s.check("IndexedDirs")
	return s.Store.IndexedDirs(ctx, id, under)
}

func (s *afterWait) RemoveDirs(ctx context.Context, id int64, dirs []string) (int64, error) {
	s.check("RemoveDirs")
	return s.Store.RemoveDirs(ctx, id, dirs)
}

func (s *afterWait) PutFiles(ctx context.Context, files []store.IndexedFile) (int64, error) {
	s.check("PutFiles")
	s.holdOnce.Do(func() {
		close(s.entered)
		<-s.release
	})
	defer s.check("PutFiles (finishing)")
	return s.Store.PutFiles(ctx, files)
}

func (s *afterWait) RemoveFiles(ctx context.Context, id int64, paths []string) (int64, error) {
	s.check("RemoveFiles")
	return s.Store.RemoveFiles(ctx, id, paths)
}

// TestWait: after the context is cancelled, Wait returns only once scans
// have ended, a database write in progress included, and nothing touches
// the store after, not even a scan asked for later.
func TestWait(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		e.write(strings.Repeat("x", i+1)+".bin", "data")
	}
	st := &afterWait{Store: e.db, t: t, entered: make(chan struct{}), release: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	ix := New(ctx, Options{Store: st, NoLowPriority: true})
	ix.Scan(e.sh, "")
	select {
	case <-st.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no files committed")
	}
	cancel()
	waited := make(chan struct{})
	go func() {
		ix.Wait()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("Wait returned during a database write")
	case <-time.After(100 * time.Millisecond):
	}
	close(st.release)
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatal("Wait didn't return")
	}
	st.done.Store(true)
	ix.Scan(e.sh, "")
	time.Sleep(100 * time.Millisecond)
	if s := ix.Status(); s.State != "idle" {
		t.Fatalf("a scan runs after Wait: %+v", s)
	}
}

// TestInvalidNamesLogged: names that aren't valid UTF-8 are logged, so they
// can be fixed: also when the files are indexed already, but once per run.
func TestInvalidNamesLogged(t *testing.T) {
	e := newEnv(t)
	const bad = "caf\xed\xa0\x80" // see filelist.listName; Windows can have this one too
	if err := os.WriteFile(filepath.Join(e.sh.Path, bad+".txt"), []byte("one"), 0o644); err != nil {
		t.Skipf("the file system refuses names that aren't UTF-8: %v", err)
	}
	e.write("café.txt", "fine")
	e.write(bad+"/two.txt", "two")
	e.scan("")
	if n := len(e.files()); n != 3 {
		t.Fatalf("%d files indexed", n)
	}

	// The daemon starts again, with everything indexed.
	var log bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.ix = New(ctx, Options{Store: e.db, NoLowPriority: true, Log: slog.New(slog.NewTextHandler(&log, nil))})
	e.scan("")
	e.scan("")
	e.ix.Wait()
	out := log.String()
	if strings.Count(out, "level=WARN") != 2 || strings.Count(out, `caf\xed\xa0\x80.txt"`) != 1 ||
		strings.Count(out, `caf\xed\xa0\x80"`) != 1 {
		t.Fatalf("log:\n%s", out)
	}
}
