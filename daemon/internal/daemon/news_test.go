// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// What a friend adds after the first list is news; renaming their share
// isn't.
func TestNewsEndToEnd(t *testing.T) {
	alice := startDaemon(t, "")
	bob := startDaemon(t, "")
	films := t.TempDir()
	writeFiles(t, films, map[string]string{"Old.mkv": "old"})
	share := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	eventually(t, "Alice indexed", func() bool {
		a, _ := shareByID(t, alice, share.ID)
		return a.Files == 1
	})
	aID, _ := befriend(t, alice, bob)
	has := func(files int64) func() bool {
		return func() bool {
			f, _ := friendState(t, bob, aID.ID)
			return f.ListState == "synced" && f.SharedFiles == files
		}
	}
	eventually(t, "Bob has Alice's list", has(1))
	news := func(p api.NewsListParams) []api.NewsEntry {
		t.Helper()
		return call[api.NewsList](t, bob, "news.list", p).Entries
	}
	if l := news(api.NewsListParams{}); len(l) != 0 {
		t.Fatalf("news in the first list: %+v", l)
	}

	writeFiles(t, films, map[string]string{"Album/one.flac": "one", "Album/two.flac": "second", "New.mkv": "new"})
	call[any](t, alice, "shares.rescan", api.ShareIDParams{ID: share.ID})
	eventually(t, "Bob has the new files", has(4))
	check := func(what string) {
		t.Helper()
		var album, film *api.NewsEntry
		l := news(api.NewsListParams{})
		for i, e := range l {
			if e.Path == "Album" {
				album = &l[i]
			} else {
				film = &l[i]
			}
		}
		if len(l) != 2 || album == nil || film == nil || !album.Whole || album.Files != 2 || album.Bytes != 9 ||
			album.Friend != aID.ID || !album.Online || *album.Have != 0 || album.File != nil ||
			film.Whole || film.Files != 1 || film.File == nil || film.File.Name != "New.mkv" {
			t.Fatalf("%s: %+v", what, l)
		}
		files := call[api.NewsFiles](t, bob, "news.files", api.NewsFilesParams{Friend: aID.ID, ShareID: album.ShareID,
			Path: album.Path, Whole: true, From: album.From, To: album.To, Offset: 1})
		if files.Total != 2 || len(files.Files) != 1 || files.Files[0].Name != "two.flac" {
			t.Fatalf("%s: files %+v", what, files)
		}
	}
	check("added")
	if l := news(api.NewsListParams{NewsFilter: api.NewsFilter{Kinds: []string{"video"}}}); len(l) != 1 || l[0].Path != "" {
		t.Fatalf("videos: %+v", l)
	}
	if err := bob.Call(ctxT(t), "news.list", api.NewsListParams{NewsFilter: api.NewsFilter{Kinds: []string{"x"}}}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("bad kind: %v", err)
	}

	// Having a copy.
	mine := t.TempDir()
	if err := os.WriteFile(filepath.Join(mine, "copy.mkv"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	call[api.Share](t, bob, "shares.add", api.ShareAddParams{Path: mine, Name: "Mine"})
	eventually(t, "Bob's copy is known", func() bool {
		l := news(api.NewsListParams{NewsFilter: api.NewsFilter{Kinds: []string{"video"}}})
		return len(l) == 1 && *l[0].Have == 1 && l[0].File.Have != nil
	})

	name := "Movies"
	call[api.Share](t, alice, "shares.update", api.ShareUpdateParams{ID: share.ID, Name: &name})
	eventually(t, "Bob sees the new name", func() bool {
		l := browse(t, bob, aID.ID, 0, "")
		return len(l.Folders) == 1 && l.Folders[0].Name == name && has(4)()
	})
	check("renamed")
}
