// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// TestBigLists: downloads.list and browse.list of 30,000 entries come in
// pages that stay under the message cap, and fit together.
func TestBigLists(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	n := 30_000
	if raceEnabled {
		// -race can't index 30,000 files in time; this is still three
		// pages of each list.
		n = 12_000
	}
	alice, bob := startDaemon(t, ""), startDaemon(t, "")
	dir := filepath.Join(t.TempDir(), "Big")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "x.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		// Empty files: they complete without transferring anything.
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file %05d.txt", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sh := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: dir, Name: "Big"})
	// The test is about paging, not speed: indexing and sending this many
	// files takes CI runners well over eventually's 15 s.
	const slow = 2 * time.Minute
	eventuallyWithin(t, slow, "Alice indexed", func() bool { s, _ := shareByID(t, alice, sh.ID); return s.Files == int64(n+1) })
	aID, _ := befriend(t, alice, bob)
	eventuallyWithin(t, slow, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == int64(n+1)
	})

	// Browse: the subfolder first, then the files, in pages.
	sid := browse(t, bob, aID.ID, 0, "").Folders[0].ShareID
	var folders, files []string
	for {
		raw := rawCall(t, bob, "browse.list", api.BrowseParams{Friend: aID.ID, ShareID: sid,
			Offset: len(folders) + len(files)})
		var l api.BrowseListing
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		if l.Total != n+1 || len(l.Folders)+len(l.Files) > api.MaxListPage {
			t.Fatalf("page of %d+%d, total %d", len(l.Folders), len(l.Files), l.Total)
		}
		f, fi := names(l)
		folders, files = append(folders, f...), append(files, fi...)
		if len(folders)+len(files) >= l.Total {
			break
		}
	}
	if len(folders) != 1 || folders[0] != "sub" || len(files) != n || files[0] != "file 00000.txt" ||
		files[n-1] != fmt.Sprintf("file %05d.txt", n-1) {
		t.Fatalf("%d folders %v, %d files", len(folders), folders, len(files))
	}
	for i := 1; i < n; i++ {
		if files[i] <= files[i-1] {
			t.Fatalf("files out of order at %d: %s, %s", i, files[i-1], files[i])
		}
	}

	// Queueing this many takes over call's 10 s under -race on CI runners
	// (4 s on a fast desktop; well under a second without -race).
	var res api.DownloadAddFolderResult
	ctx, cancel := context.WithTimeout(context.Background(), slow)
	defer cancel()
	if err := bob.Call(ctx, "downloads.addFolder", api.DownloadAddFolderParams{Friend: aID.ID, ShareID: sid}, &res); err != nil {
		t.Fatalf("downloads.addFolder: %v", err)
	}
	queued := n + 1 // with sub/x.txt
	if res.Files != queued {
		t.Fatalf("queued %d files", res.Files)
	}
	var all []api.Download
	var rev int64
	for {
		raw := rawCall(t, bob, "downloads.list", api.DownloadListParams{Offset: len(all)})
		var l api.DownloadList
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		if l.Total != queued || len(l.Downloads) > api.MaxListPage || len(l.Groups) != 1 {
			t.Fatalf("page of %d, total %d, %d groups", len(l.Downloads), l.Total, len(l.Groups))
		}
		if len(all) > 0 && l.Revision != rev {
			t.Fatalf("revision changed from %d to %d", rev, l.Revision)
		}
		rev = l.Revision
		all = append(all, l.Downloads...)
		if len(all) >= l.Total {
			break
		}
	}
	seen := map[int64]bool{}
	for _, d := range all {
		if seen[d.ID] || d.GroupID != res.Group.ID {
			t.Fatalf("download %+v repeated or in the wrong group", d)
		}
		seen[d.ID] = true
	}
	if len(seen) != queued {
		t.Fatalf("%d downloads", len(seen))
	}

	// A bad page request is refused.
	if err := bob.Call(ctxT(t), "downloads.list", api.DownloadListParams{Limit: api.MaxListPage + 1}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("oversized page: %v", err)
	}
}

// rawCall calls a method and checks the reply fits in a message.
func rawCall(t *testing.T, c *control.Client, method string, params any) json.RawMessage {
	t.Helper()
	var raw json.RawMessage
	if err := c.Call(ctxT(t), method, params, &raw); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	if len(raw) > control.MaxMessageSize/2 {
		t.Fatalf("%s: a %d byte page", method, len(raw))
	}
	return raw
}
