// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// Two friends see which files only one of them has, and a download of those
// takes them off the list.
func TestOnlyCopiesEndToEnd(t *testing.T) {
	alice := startDaemon(t, "")
	bob := startDaemon(t, "")
	films, his := t.TempDir(), t.TempDir()
	writeFiles(t, films, map[string]string{"Rare/one": "one", "Rare/two": "second", "Rare/both": "both", "Common/both": "both"})
	writeFiles(t, his, map[string]string{"both": "both"})
	share := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	hisShare := call[api.Share](t, bob, "shares.add", api.ShareAddParams{Path: his, Name: "His"})
	eventually(t, "indexed", func() bool {
		a, _ := shareByID(t, alice, share.ID)
		b, _ := shareByID(t, bob, hisShare.ID)
		return a.Files == 4 && b.Files == 1
	})
	own := func(p api.ShareBrowseParams) api.BrowseListing {
		t.Helper()
		p.OnlyCopies = true
		return call[api.BrowseListing](t, alice, "shares.browse", p)
	}
	total := func() api.OnlyCopies { return call[api.OnlyCopies](t, alice, "stats.onlyCopies", nil) }
	if n := total(); n != (api.OnlyCopies{Files: 3, Bytes: 13}) {
		t.Fatalf("without friends %+v", n)
	}

	aID, bID := befriend(t, alice, bob)
	eventually(t, "the lists arrived", func() bool {
		a, _ := friendState(t, bob, aID.ID)
		b, _ := friendState(t, alice, bID.ID)
		return a.ListState == "synced" && a.SharedFiles == 4 && b.ListState == "synced" && b.SharedFiles >= 1
	})
	eventually(t, "Alice's only copies", func() bool { return total() == api.OnlyCopies{Files: 2, Bytes: 9} })
	eventually(t, "Alice's folders", func() bool {
		l := own(api.ShareBrowseParams{AsFriend: bID.ID, ShareID: share.ID})
		folders, _ := names(l)
		return slices.Equal(folders, []string{"Rare"}) && l.Folders[0].Files == 2 && l.Folders[0].Bytes == 9
	})
	from := func(path string) api.BrowseListing {
		t.Helper()
		return call[api.BrowseListing](t, bob, "browse.list",
			api.BrowseParams{Friend: aID.ID, ShareID: share.ID, Path: path, OnlyCopies: true})
	}
	if _, files := names(from("Rare")); !slices.Equal(files, []string{"one", "two"}) {
		t.Fatalf("Bob sees %q", files)
	}
	params := api.DownloadAddFolderParams{Friend: aID.ID, ShareID: share.ID, Path: "Common", OnlyCopies: true}
	if err := bob.Call(ctxT(t), "downloads.addFolder", params, nil); err == nil {
		t.Fatal("a folder without only copies was added")
	}
	params.Path = "Rare"
	if r := call[api.DownloadAddFolderResult](t, bob, "downloads.addFolder", params); r.Files != 2 || r.Bytes != 9 {
		t.Fatalf("added %+v", r)
	}
	eventually(t, "Bob's copies count for both", func() bool {
		return total() == api.OnlyCopies{} && from("").Total == 0 && own(api.ShareBrowseParams{}).Total == 0
	})
}
