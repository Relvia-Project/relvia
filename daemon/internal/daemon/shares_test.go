// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

func shareByID(t *testing.T, c *control.Client, id int64) (api.Share, bool) {
	t.Helper()
	for _, s := range call[[]api.Share](t, c, "shares.list", nil) {
		if s.ID == id {
			return s, true
		}
	}
	return api.Share{}, false
}

// TestSharesEndToEnd adds a share, waits for it to be indexed, checks that
// live edits are picked up by the watcher, and removes it again.
func TestSharesEndToEnd(t *testing.T) {
	c := startDaemon(t, "")
	var events notifications
	events.attach(c)
	call[api.SubscribeResult](t, c, "daemon.subscribe", api.SubscribeParams{Topics: []string{"index", "share"}})

	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("world!"), 0o644)

	if err := c.Call(ctxT(t), "shares.add", api.ShareAddParams{Path: "relative"}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("relative path: %v", err)
	}
	sh := call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: root})
	if sh.Name != filepath.Base(root) || !sh.AllFriends {
		t.Fatalf("added %+v", sh)
	}
	for _, p := range []string{root, filepath.Join(root, "sub"), filepath.Dir(root)} {
		if err := c.Call(ctxT(t), "shares.add", api.ShareAddParams{Path: p}, nil); rpcCode(err) != control.CodeInvalidParams {
			t.Fatalf("overlapping share %s: %v", p, err)
		}
	}

	eventually(t, "initial index", func() bool {
		s, _ := shareByID(t, c, sh.ID)
		return s.Files == 2 && s.Bytes == 11
	})
	eventually(t, "index.progress event", func() bool {
		return events.has(func(m string, p json.RawMessage) bool {
			var st api.IndexStatus
			return m == "index.progress" && json.Unmarshal(p, &st) == nil && st.FilesDone == 2
		})
	})

	if s, _ := shareByID(t, c, sh.ID); s.Watch != "watching" {
		t.Fatalf("watch state %q", s.Watch)
	}

	// Live edits: a new file in a subfolder, a new folder, a deletion.
	os.WriteFile(filepath.Join(root, "sub", "c.txt"), []byte("c"), 0o644)
	os.MkdirAll(filepath.Join(root, "new", "deeper"), 0o755)
	os.WriteFile(filepath.Join(root, "new", "deeper", "d.txt"), []byte("dd"), 0o644)
	os.Remove(filepath.Join(root, "a.txt"))
	eventually(t, "watcher picking up edits", func() bool {
		s, _ := shareByID(t, c, sh.ID)
		return s.Files == 3 && s.Bytes == 9
	})

	// Watching off: edits wait for a rescan; turning it back on catches up.
	no, yes, daily := false, true, 24*60
	up := call[api.Share](t, c, "shares.update", api.ShareUpdateParams{ID: sh.ID, Watch: &no, RescanMinutes: &daily})
	if up.WatchEnabled || up.Watch != "off" || up.RescanMinutes != daily || up.DefaultRescanMinutes != 6*60 {
		t.Fatalf("after turning watching off: %+v", up)
	}
	os.WriteFile(filepath.Join(root, "unwatched.txt"), []byte("u"), 0o644)
	time.Sleep(3500 * time.Millisecond) // longer than the watcher's debounce
	if s, _ := shareByID(t, c, sh.ID); s.Files != 3 {
		t.Fatalf("unwatched share picked up an edit: %d files", s.Files)
	}
	up = call[api.Share](t, c, "shares.update", api.ShareUpdateParams{ID: sh.ID, Watch: &yes})
	if !up.WatchEnabled || up.RescanMinutes != daily {
		t.Fatalf("after turning watching on: %+v", up)
	}
	eventually(t, "catch-up scan after watching is turned on", func() bool {
		s, _ := shareByID(t, c, sh.ID)
		return s.Files == 4 && s.Watch == "watching"
	})

	off := false
	up = call[api.Share](t, c, "shares.update", api.ShareUpdateParams{ID: sh.ID, AllFriends: &off})
	if up.AllFriends {
		t.Fatalf("update %+v", up)
	}
	st := call[api.IndexStatus](t, c, "index.pause", nil)
	if st.State != api.IndexPaused {
		t.Fatalf("pause: %+v", st)
	}
	call[api.IndexStatus](t, c, "index.resume", nil)

	call[bool](t, c, "shares.remove", api.ShareIDParams{ID: sh.ID})
	if _, ok := shareByID(t, c, sh.ID); ok {
		t.Fatal("share still listed")
	}
}

// TestOwnFoldersNotShared: the daemon's own folder (--home) and its logs
// can't be shared, and a share of a folder holding them leaves out the
// daemon's files (keys, database, config, logs) but not other subfolders.
func TestOwnFoldersNotShared(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "relvia")
	c, _ := startDaemonIn(t, home, "")
	writeFiles(t, base, map[string]string{"music/a.mp3": "a", "relvia/downloads/song.mp3": "song"})
	for _, p := range []string{home, filepath.Join(home, "logs")} {
		if err := c.Call(ctxT(t), "shares.add", api.ShareAddParams{Path: p}, nil); rpcCode(err) != control.CodeInvalidParams {
			t.Fatalf("sharing %s: %v", p, err)
		}
	}
	sh := call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: base})
	eventually(t, "indexed", func() bool {
		s, _ := shareByID(t, c, sh.ID)
		return s.Files >= 2 && call[api.IndexStatus](t, c, "index.status", nil).State == "idle"
	})
	if s, _ := shareByID(t, c, sh.ID); s.Files != 2 {
		t.Fatalf("%d files shared, want music/a.mp3 and relvia/downloads/song.mp3", s.Files)
	}
}
