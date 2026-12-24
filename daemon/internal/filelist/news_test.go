// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// New files are listed by the folders that are new, however many updates
// they came in.
func TestNews(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "relvia.db")
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	s := New(ctx, Options{Store: db})
	alice, bob := identity.PeerID{1}, identity.PeerID{2}
	n := byte(0)
	put := func(p identity.PeerID, share int64, dir, name string, size, seen int64) {
		t.Helper()
		n++
		h := make([]byte, 32)
		h[0] = n
		c := store.RemoteChange{RemoteFile: store.RemoteFile{ShareID: share, Dir: dir, Name: name, Size: size, RootHash: h}}
		if err := db.ApplyRemoteChanges(ctx, p, []store.RemoteChange{c}); err != nil {
			t.Fatal(err)
		}
		if _, err := raw.ExecContext(ctx, `UPDATE remote_files SET first_seen = ? WHERE peer_id = ? AND root_hash = ?`,
			seen, p[:], h); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		l := s.listLocked(p)
		l.share(share).name = fmt.Sprint("Share", share)
		s.applyLocked(l, []store.RemoteChange{c})
		s.mu.Unlock()
	}
	show := func(q NewsFilter, limit int) []string {
		t.Helper()
		list, err := s.News(ctx, q, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range list {
			what := "in"
			if e.Below {
				what = "all"
			}
			files, total, err := s.NewsFiles(ctx, e, q, 0, 100)
			if err != nil || int64(total) != e.Files || len(files) != total {
				t.Fatalf("%+v: files %v, %d, %v", e, files, total, err)
			}
			out = append(out, fmt.Sprintf("%d %s/%s %s %d/%d", e.Peer[0], e.ShareName, e.Dir, what, e.Files, e.Bytes))
		}
		return out
	}
	check := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s:\n got %q\nwant %q", what, got, want)
		}
	}
	check("nothing", show(NewsFilter{}, 10))

	const hour = 3600
	put(alice, 1, "", "readme.txt", 1, 0)
	put(alice, 1, "Photos", "old.jpg", 1, 0)
	// An album that took an hour to arrive, a bit at a time.
	put(alice, 1, "Music/Album/CD1", "1.flac", 10, 10*hour)
	put(alice, 1, "Music/Album/CD1", "2.flac", 10, 10*hour+1500)
	put(alice, 1, "Music/Album/CD2", "1.flac", 10, 10*hour+3000)
	put(alice, 1, "Music/Album", "cover.jpg", 2, 10*hour+3000)
	put(alice, 1, "Music", "old.flac", 1, 0)
	// Meanwhile, Bob opened a share.
	put(bob, 7, "Films", "a.mkv", 1000, 10*hour+100)
	put(bob, 7, "Films/Extra", "b.mkv", 1000, 10*hour+100)
	// Later: more in a folder with others.
	put(alice, 1, "Photos", "new1.jpg", 5, 20*hour)
	put(alice, 1, "Photos", "new2.jpg", 5, 20*hour)
	all := []string{"1 Share1/Photos in 2/10", "1 Share1/Music/Album all 4/32", "2 Share7/ all 2/2000"}
	check("all", show(NewsFilter{}, 10), all...)
	for limit := 1; limit <= 3; limit++ {
		check(fmt.Sprint("limit ", limit), show(NewsFilter{}, limit), all[:limit]...)
	}

	check("friend", show(NewsFilter{Friends: []identity.PeerID{bob}}, 10), all[2])
	check("kind", show(NewsFilter{Kinds: []search.Kind{search.KindAudio}}, 10), "1 Share1/Music/Album all 3/30")
	check("size", show(NewsFilter{MinSize: 5, MaxSize: 999}, 10), all[0], "1 Share1/Music/Album all 3/30")
	list, _ := s.News(ctx, NewsFilter{Kinds: []search.Kind{search.KindImage}}, 10)
	if len(list) != 2 || list[0].Filtered || !list[1].Filtered {
		t.Fatalf("filtered: %+v", list)
	}
}
