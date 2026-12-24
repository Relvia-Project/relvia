// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// befriend makes two daemons friends (both add the other) and waits until
// they're connected.
func befriend(t *testing.T, a, b *control.Client) (aID, bID api.Identity) {
	t.Helper()
	aID = call[api.Identity](t, a, "identity.get", nil)
	bID = call[api.Identity](t, b, "identity.get", nil)
	call[api.Friend](t, a, "friends.add", api.FriendCodeParams{Code: bID.FriendCode})
	call[api.Friend](t, b, "friends.add", api.FriendCodeParams{Code: aID.FriendCode})
	eventually(t, "friends online", func() bool {
		fa, _ := friendState(t, a, bID.ID)
		fb, _ := friendState(t, b, aID.ID)
		return fa.State == api.FriendOnline && fb.State == api.FriendOnline
	})
	return aID, bID
}

func browse(t *testing.T, c *control.Client, friend string, share int64, path string) api.BrowseListing {
	t.Helper()
	return call[api.BrowseListing](t, c, "browse.list", api.BrowseParams{Friend: friend, ShareID: share, Path: path})
}

func names(l api.BrowseListing) (folders, files []string) {
	for _, f := range l.Folders {
		folders = append(folders, f.Name)
	}
	for _, f := range l.Files {
		files = append(files, f.Name)
	}
	return folders, files
}

func searchNames(t *testing.T, c *control.Client, p api.SearchParams) []string {
	t.Helper()
	var out []string
	for _, r := range call[api.SearchResults](t, c, "search.query", p).Results {
		out = append(out, r.Name)
	}
	return out
}

// TestFileListsEndToEnd is the Phase 3 sync test: Alice's shares reach Bob
// filtered by visibility, edits arrive as deltas, visibility and name
// changes as snapshots, Bob can browse and search them (also offline and
// after a restart), and they're gone when Bob removes Alice.
func TestFileListsEndToEnd(t *testing.T) {
	alice := startDaemon(t, "")
	bobHome := t.TempDir()
	bob, stopBob := startDaemonIn(t, bobHome, "")
	carol := startDaemon(t, "")

	films, private := t.TempDir(), t.TempDir()
	writeFiles(t, films, map[string]string{
		"The.Avengers.2012.1080p.mkv":         "avengers",
		"Sci-Fi/Alien (1979).mkv":             "alien",
		"Sci-Fi/Deep/Blade Runner.mkv":        "blade runner",
		"TV/Breaking Bad/Season 1/S01E01.mkv": "pilot",
	})
	writeFiles(t, private, map[string]string{"diary.txt": "secret"})
	filmsShare := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	no := false
	privShare := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: private, Name: "Private", AllFriends: &no})
	eventually(t, "Alice indexed", func() bool {
		a, _ := shareByID(t, alice, filmsShare.ID)
		p, _ := shareByID(t, alice, privShare.ID)
		return a.Files == 4 && p.Files == 1
	})

	aID, bID := befriend(t, alice, bob)
	var bobEvents notifications
	bobEvents.attach(bob)
	call[api.SubscribeResult](t, bob, "daemon.subscribe", api.SubscribeParams{Topics: []string{"filelist"}})

	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 4
	})
	f, _ := friendState(t, bob, aID.ID)
	if f.SharedBytes != int64(len("avengers")+len("alien")+len("blade runner")+len("pilot")) || f.ListSyncedAt == nil {
		t.Fatalf("Bob's view of Alice: %+v", f)
	}

	// Browse: only the share visible to Bob, with folder totals.
	top := browse(t, bob, aID.Fingerprint, 0, "")
	if len(top.Folders) != 1 || top.Folders[0].Name != "Films" || top.Folders[0].Files != 4 || !top.Online {
		t.Fatalf("top %+v", top)
	}
	sid := top.Folders[0].ShareID
	root := browse(t, bob, aID.ID, sid, "")
	if folders, files := names(root); !slices.Equal(folders, []string{"Sci-Fi", "TV"}) ||
		!slices.Equal(files, []string{"The.Avengers.2012.1080p.mkv"}) || root.ShareName != "Films" {
		t.Fatalf("root %+v", root)
	}
	if root.Files[0].Kind != "video" || len(root.Files[0].Hash) != 64 || root.Files[0].Size != 8 {
		t.Fatalf("file %+v", root.Files[0])
	}
	sci := browse(t, bob, aID.ID, sid, "Sci-Fi")
	if folders, files := names(sci); !slices.Equal(folders, []string{"Deep"}) || !slices.Equal(files, []string{"Alien (1979).mkv"}) ||
		sci.Folders[0].Files != 1 || sci.Folders[0].HasFolders || !root.Folders[0].HasFolders {
		t.Fatalf("Sci-Fi %+v", sci)
	}
	if err := bob.Call(ctxT(t), "browse.list", api.BrowseParams{Friend: aID.ID, ShareID: sid, Path: "nope"}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("missing folder: %v", err)
	}
	if err := bob.Call(ctxT(t), "browse.list", api.BrowseParams{Friend: aID.ID, ShareID: privShare.ID}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("private share browsable: %v", err)
	}

	// Search, with filters.
	res := call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "avngers"})
	if len(res.Results) != 1 || res.Results[0].Name != "The.Avengers.2012.1080p.mkv" || res.Results[0].Sources != 1 ||
		res.Results[0].Online != 1 || res.Results[0].Kind != "video" || res.Results[0].Locations[0].ShareName != "Films" {
		t.Fatalf("search %+v", res)
	}
	if got := searchNames(t, bob, api.SearchParams{Text: "breaking bad s01e01"}); !slices.Equal(got, []string{"S01E01.mkv"}) {
		t.Fatalf("path search %q", got)
	}
	// Folders are found by name, also ones with only folders in them.
	res = call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "sci fi"})
	if len(res.Folders) != 1 || res.TotalFolders != 1 || res.Folders[0].Path != "Sci-Fi" || res.Folders[0].Name != "Sci-Fi" ||
		res.Folders[0].Friend != aID.ID || res.Folders[0].ShareID != sid || res.Folders[0].ShareName != "Films" ||
		res.Folders[0].Files != 2 || !res.Folders[0].Online {
		t.Fatalf("folder search %+v", res)
	}
	if got := searchNames(t, bob, api.SearchParams{Text: "diary"}); len(got) != 0 {
		t.Fatalf("private file found: %q", got)
	}
	if got := searchNames(t, bob, api.SearchParams{Text: "alien", Kinds: []string{"audio"}}); len(got) != 0 {
		t.Fatalf("kind filter: %q", got)
	}
	if got := searchNames(t, bob, api.SearchParams{Text: "mkv", MinSize: 10}); !slices.Equal(got, []string{"Blade Runner.mkv"}) {
		t.Fatalf("size filter: %q", got)
	}
	if err := bob.Call(ctxT(t), "search.query", api.SearchParams{Text: "x", Kinds: []string{"bogus"}}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("bad kind: %v", err)
	}

	// Files Bob already has (same content, any name, any share of his) are
	// marked.
	mine := t.TempDir()
	writeFiles(t, mine, map[string]string{"old/alien copy.mkv": "alien"})
	mineShare := call[api.Share](t, bob, "shares.add", api.ShareAddParams{Path: mine, Name: "Mine", AllFriends: &no})
	eventually(t, "Bob indexed", func() bool {
		s, _ := shareByID(t, bob, mineShare.ID)
		return s.Files == 1
	})
	want := api.LocalCopy{ShareID: mineShare.ID, ShareName: "Mine", Path: "old/alien copy.mkv"}
	if got := browse(t, bob, aID.ID, sid, "Sci-Fi").Files[0]; got.Have == nil || *got.Have != want {
		t.Fatalf("browse have %+v", got.Have)
	}
	if got := browse(t, bob, aID.ID, sid, "").Files[0]; got.Have != nil {
		t.Fatalf("browse not had %+v", got.Have)
	}
	res = call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "alien"})
	if len(res.Results) != 1 || res.Results[0].Have == nil || *res.Results[0].Have != want {
		t.Fatalf("search have %+v", res)
	}
	if res = call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "avengers"}); len(res.Results) != 1 || res.Results[0].Have != nil {
		t.Fatalf("search not had %+v", res)
	}

	// Edits arrive as deltas.
	writeFiles(t, films, map[string]string{"Sci-Fi/Moon (2009).mkv": "moon"})
	os.Remove(filepath.Join(films, "Sci-Fi", "Deep", "Blade Runner.mkv"))
	eventually(t, "delta at Bob", func() bool {
		_, files := names(browse(t, bob, aID.ID, sid, "Sci-Fi"))
		return slices.Equal(files, []string{"Alien (1979).mkv", "Moon (2009).mkv"})
	})
	eventually(t, "empty folder dropped", func() bool {
		folders, _ := names(browse(t, bob, aID.ID, sid, "Sci-Fi"))
		return len(folders) == 0
	})
	if got := searchNames(t, bob, api.SearchParams{Text: "moon"}); !slices.Equal(got, []string{"Moon (2009).mkv"}) {
		t.Fatalf("new file not searchable: %q", got)
	}
	eventually(t, "a filelist.changed event", func() bool {
		return bobEvents.has(func(m string, _ json.RawMessage) bool { return m == "filelist.changed" })
	})

	// Visibility and names: the private share opens to Bob, Films is renamed.
	call[api.Share](t, alice, "shares.update", api.ShareUpdateParams{ID: privShare.ID, Friends: &[]string{bID.ID}})
	newName := "Movies"
	call[api.Share](t, alice, "shares.update", api.ShareUpdateParams{ID: filmsShare.ID, Name: &newName})
	eventually(t, "visibility and rename at Bob", func() bool {
		folders, _ := names(browse(t, bob, aID.ID, 0, ""))
		return slices.Equal(folders, []string{"Movies", "Private"})
	})
	if got := searchNames(t, bob, api.SearchParams{Text: "diary"}); !slices.Equal(got, []string{"diary.txt"}) {
		t.Fatalf("newly visible file: %q", got)
	}

	// The same file at two friends is one result with two sources.
	cID, _ := befriend(t, carol, bob)
	cf := t.TempDir()
	writeFiles(t, cf, map[string]string{"avengers copy.mkv": "avengers"})
	call[api.Share](t, carol, "shares.add", api.ShareAddParams{Path: cf})
	eventually(t, "Carol's list at Bob", func() bool {
		f, _ := friendState(t, bob, cID.ID)
		return f.SharedFiles == 1
	})
	res = call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "avengers"})
	if len(res.Results) != 1 || res.Results[0].Sources != 2 || len(res.Results[0].Locations) != 2 {
		t.Fatalf("two sources: %+v", res)
	}
	if got := call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "avengers", Friends: []string{cID.Fingerprint}}); len(got.Results) != 1 || got.Results[0].Sources != 1 || got.Results[0].Name != "avengers copy.mkv" {
		t.Fatalf("friend filter: %+v", got)
	}

	// Offline and after a restart, Alice's list stays browsable and
	// searchable; online-only search skips her.
	stopBob()
	bob, _ = startDaemonIn(t, bobHome, "")
	if folders, _ := names(browse(t, bob, aID.ID, 0, "")); !slices.Equal(folders, []string{"Movies", "Private"}) {
		t.Fatalf("after restart: %q", folders)
	}
	if got := searchNames(t, bob, api.SearchParams{Text: "alien"}); !slices.Equal(got, []string{"Alien (1979).mkv"}) {
		t.Fatalf("search after restart: %q", got)
	}
	call[bool](t, alice, "friends.remove", api.FriendIDParams{ID: bID.ID}) // Alice drops Bob: she goes offline for him
	eventually(t, "Alice offline", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.State != api.FriendOnline
	})
	if l := browse(t, bob, aID.ID, 0, ""); len(l.Folders) != 2 || l.Online {
		t.Fatalf("offline browse %+v", l)
	}
	eventually(t, "Carol online again", func() bool {
		f, _ := friendState(t, bob, cID.ID)
		return f.State == api.FriendOnline
	})
	if got := searchNames(t, bob, api.SearchParams{Text: "avengers", OnlineOnly: true}); !slices.Equal(got, []string{"avengers copy.mkv"}) {
		t.Fatalf("online only: %q", got)
	}

	// Removing a friend deletes their list.
	call[bool](t, bob, "friends.remove", api.FriendIDParams{ID: aID.ID})
	if got := searchNames(t, bob, api.SearchParams{Text: "alien"}); len(got) != 0 {
		t.Fatalf("removed friend's files found: %q", got)
	}
	for _, r := range call[api.SearchResults](t, bob, "search.query", api.SearchParams{Text: "mkv"}).Results {
		for _, l := range r.Locations {
			if strings.EqualFold(l.Friend, aID.ID) {
				t.Fatalf("location from removed friend: %+v", l)
			}
		}
	}
}

// TestFileListsBusy: six friends fetch Alice's list at once, more than she
// sends at a time. Those refused as busy aren't failed: they ask again a
// little later, and all six end synced.
func TestFileListsBusy(t *testing.T) {
	var hold atomic.Bool
	var served, refused atomic.Int32
	gate := make(chan struct{})
	alice, _ := startDaemonWith(t, t.TempDir(), "", func(o *Options) {
		o.listServe = func(busy bool) {
			switch {
			case !hold.Load():
			case busy:
				refused.Add(1)
			default:
				served.Add(1)
				<-gate
			}
		}
	})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release) // before Alice stops, or she waits for the held ones
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.txt": "a", "b/c.txt": "c"})
	sh := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: dir, Name: "Music"})
	eventually(t, "Alice indexed", func() bool { s, _ := shareByID(t, alice, sh.ID); return s.Files == 2 })
	const n, slots = 6, 4 // slots: filelist's maxServing
	friends := make([]*control.Client, n)
	var aID api.Identity
	for i := range friends {
		friends[i] = startDaemon(t, "")
		aID, _ = befriend(t, alice, friends[i])
	}
	for _, f := range friends {
		eventually(t, "a friend has Alice's list", func() bool {
			st, _ := friendState(t, f, aID.ID)
			return st.ListState == "synced" && st.SharedFiles == 2
		})
	}

	// A rename: everyone needs a new snapshot, at once. Alice holds the
	// ones she serves until the others have been refused.
	hold.Store(true)
	name := "Albums"
	call[api.Share](t, alice, "shares.update", api.ShareUpdateParams{ID: sh.ID, Name: &name})
	eventually(t, "four served, the others refused", func() bool {
		return served.Load() == slots && refused.Load() >= n-slots
	})
	for _, f := range friends {
		if st, _ := friendState(t, f, aID.ID); st.ListState == "error" {
			t.Fatalf("busy counted as a failure: %+v", st)
		}
	}
	release()
	for _, f := range friends {
		eventually(t, "a friend has the new list", func() bool {
			st, _ := friendState(t, f, aID.ID)
			if st.ListState != "synced" {
				return false
			}
			top := browse(t, f, aID.ID, 0, "")
			return len(top.Folders) == 1 && top.Folders[0].Name == "Albums"
		})
	}
}

// TestFileListSnapshotStaged: a full snapshot (here after a rename) replaces
// Bob's copy of Alice's list only once it's complete. While it arrives, and
// if it fails, Browse and Search show the copy he had.
func TestFileListSnapshotStaged(t *testing.T) {
	var cutting atomic.Bool
	reached := make(chan struct{}, 1)
	release := make(chan struct{})
	bob, _ := startDaemonWith(t, t.TempDir(), "", func(o *Options) {
		o.listBatch = func(full bool) error {
			if !full || !cutting.Load() {
				return nil
			}
			select {
			case reached <- struct{}{}:
			default:
			}
			<-release
			return errors.New("cut off")
		}
	})
	let := sync.OnceFunc(func() { close(release) })
	t.Cleanup(let) // before Bob stops
	alice := startDaemon(t, "")
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Alien.mkv": "alien", "Sci-Fi/Blade Runner.mkv": "blade runner"})
	sh := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: dir, Name: "Films"})
	eventually(t, "Alice indexed", func() bool { s, _ := shareByID(t, alice, sh.ID); return s.Files == 2 })
	aID, _ := befriend(t, alice, bob)
	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 2
	})
	shows := func(name string) {
		t.Helper()
		top := browse(t, bob, aID.ID, 0, "")
		if len(top.Folders) != 1 || top.Folders[0].Name != name || top.Folders[0].Files != 2 {
			t.Fatalf("Bob's view of Alice's shares: %+v; want %q with 2 files", top.Folders, name)
		}
		if got := searchNames(t, bob, api.SearchParams{Text: "blade runner"}); !slices.Equal(got, []string{"Blade Runner.mkv"}) {
			t.Fatalf("search: %q", got)
		}
	}
	rename := func(name string) {
		call[api.Share](t, alice, "shares.update", api.ShareUpdateParams{ID: sh.ID, Name: &name})
	}
	shows("Films")

	cutting.Store(true)
	rename("Movies")
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("no snapshot")
	}
	shows("Films") // while the snapshot arrives
	let()
	eventually(t, "the transfer failed", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "error"
	})
	shows("Films") // after it failed

	cutting.Store(false)
	rename("Cinema")
	eventually(t, "the new list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		top := browse(t, bob, aID.ID, 0, "")
		return f.ListState == "synced" && len(top.Folders) == 1 && top.Folders[0].Name == "Cinema"
	})
	shows("Cinema")
}

// TestFileListUpdatesPerFriend: a change in a folder Bob can't see doesn't
// reach him (no update, so no fetch), and a change he can see does.
func TestFileListUpdatesPerFriend(t *testing.T) {
	var served atomic.Int32
	alice, _ := startDaemonWith(t, t.TempDir(), "", func(o *Options) {
		o.listServe = func(busy bool) {
			if !busy {
				served.Add(1)
			}
		}
	})
	bob := startDaemon(t, "")
	films, hidden := t.TempDir(), t.TempDir()
	writeFiles(t, films, map[string]string{"Alien.mkv": "alien"})
	writeFiles(t, hidden, map[string]string{"diary.txt": "secret"})
	no := false
	filmsShare := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	hiddenShare := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: hidden, Name: "Hidden", AllFriends: &no})
	indexed := func(id, files int64) {
		t.Helper()
		call[bool](t, alice, "shares.rescan", api.ShareIDParams{ID: id})
		eventually(t, "Alice indexed", func() bool { s, _ := shareByID(t, alice, id); return s.Files == files })
	}
	indexed(filmsShare.ID, 1)
	indexed(hiddenShare.ID, 1)
	aID, bID := befriend(t, alice, bob)
	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 1
	})
	// Both dialed, so the connection Bob synced over may still lose the
	// duplicate race, and the one that replaces it starts another fetch.
	// Count from when the connection and Bob's fetches have settled.
	var last [3]int64
	stable := 0
	eventually(t, "one settled connection", func() bool {
		fa, _ := friendState(t, alice, bID.ID)
		fb, _ := friendState(t, bob, aID.ID)
		if fa.State != api.FriendOnline || fb.State != api.FriendOnline || fa.ConnectedAt == nil ||
			fb.ConnectedAt == nil || fb.ListState != "synced" {
			stable = 0
			return false
		}
		now := [3]int64{int64(served.Load()), fa.ConnectedAt.UnixNano(), fb.ConnectedAt.UnixNano()}
		if now != last {
			last, stable = now, 0
			return false
		}
		stable++
		return stable >= 40 // a second
	})
	before := served.Load()

	writeFiles(t, hidden, map[string]string{"diary 2.txt": "more secrets"})
	indexed(hiddenShare.ID, 2)
	time.Sleep(3 * time.Second) // longer than filelist's announceEvery
	if n := served.Load() - before; n != 0 {
		t.Fatalf("Bob fetched %d times after a change he can't see", n)
	}

	writeFiles(t, films, map[string]string{"Blade Runner.mkv": "blade runner"})
	indexed(filmsShare.ID, 2)
	eventually(t, "Bob has the new film", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 2
	})
	if n := served.Load() - before; n != 1 {
		t.Fatalf("%d fetches for one change", n)
	}
}

// TestSharesBrowse browses our own shares: all of them, or as one friend
// sees them, which must match what that friend gets in our list.
func TestSharesBrowse(t *testing.T) {
	alice := startDaemon(t, "")
	bob := startDaemon(t, "")
	films, private := t.TempDir(), t.TempDir()
	writeFiles(t, films, map[string]string{
		"The.Avengers.2012.1080p.mkv":         "avengers",
		"Sci-Fi/Alien (1979).mkv":             "alien",
		"Sci-Fi/Deep/Blade Runner.mkv":        "blade runner",
		"TV/Breaking Bad/Season 1/S01E01.mkv": "pilot",
	})
	writeFiles(t, private, map[string]string{"diary.txt": "secret"})
	filmsShare := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	no := false
	privShare := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: private, Name: "Private", AllFriends: &no})
	eventually(t, "Alice indexed", func() bool {
		a, _ := shareByID(t, alice, filmsShare.ID)
		p, _ := shareByID(t, alice, privShare.ID)
		return a.Files == 4 && p.Files == 1
	})
	own := func(p api.ShareBrowseParams) api.BrowseListing {
		t.Helper()
		return call[api.BrowseListing](t, alice, "shares.browse", p)
	}

	// Everything: both shares, with totals.
	top := own(api.ShareBrowseParams{})
	if folders, _ := names(top); !slices.Equal(folders, []string{"Films", "Private"}) || top.Total != 2 ||
		top.Folders[0].Files != 4 || top.Folders[0].Bytes != int64(len("avengers")+len("alien")+len("blade runner")+len("pilot")) ||
		!top.Folders[0].HasFolders || top.Folders[1].HasFolders || top.Friend != "" {
		t.Fatalf("top %+v", top)
	}
	root := own(api.ShareBrowseParams{ShareID: filmsShare.ID})
	if folders, files := names(root); !slices.Equal(folders, []string{"Sci-Fi", "TV"}) ||
		!slices.Equal(files, []string{"The.Avengers.2012.1080p.mkv"}) || root.ShareName != "Films" || root.Total != 3 {
		t.Fatalf("root %+v", root)
	}
	if sci, tv := root.Folders[0], root.Folders[1]; sci.Files != 2 || !sci.HasFolders || tv.Files != 1 || !tv.HasFolders {
		t.Fatalf("root folders %+v", root.Folders)
	}
	sci := own(api.ShareBrowseParams{ShareID: filmsShare.ID, Path: "Sci-Fi"})
	if folders, files := names(sci); !slices.Equal(folders, []string{"Deep"}) || !slices.Equal(files, []string{"Alien (1979).mkv"}) ||
		sci.Folders[0].HasFolders || sci.Files[0].Kind != "video" || len(sci.Files[0].Hash) != 64 {
		t.Fatalf("Sci-Fi %+v", sci)
	}
	tv := own(api.ShareBrowseParams{ShareID: filmsShare.ID, Path: "/TV/"})
	if folders, files := names(tv); !slices.Equal(folders, []string{"Breaking Bad"}) || len(files) != 0 || tv.Path != "TV" {
		t.Fatalf("TV %+v", tv)
	}
	page := own(api.ShareBrowseParams{ShareID: filmsShare.ID, Offset: 1, Limit: 1})
	if folders, files := names(page); !slices.Equal(folders, []string{"TV"}) || len(files) != 0 || page.Total != 3 {
		t.Fatalf("page %+v", page)
	}
	if err := alice.Call(ctxT(t), "shares.browse", api.ShareBrowseParams{ShareID: filmsShare.ID, Path: "nope"}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("missing folder: %v", err)
	}

	// As Bob sees it: only Films, exactly as his copy of the list.
	aID, bID := befriend(t, alice, bob)
	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 4
	})
	asBob := own(api.ShareBrowseParams{AsFriend: bID.ID})
	if folders, _ := names(asBob); !slices.Equal(folders, []string{"Films"}) || asBob.Friend != bID.ID {
		t.Fatalf("as Bob %+v", asBob)
	}
	for _, p := range []string{"", "Sci-Fi", "Sci-Fi/Deep", "TV/Breaking Bad"} {
		mine := own(api.ShareBrowseParams{AsFriend: bID.Fingerprint, ShareID: filmsShare.ID, Path: p})
		his := browse(t, bob, aID.ID, filmsShare.ID, p)
		mine.Friend, mine.Online, his.Friend, his.Online = "", false, "", false
		for i := range his.Files {
			his.Files[i].Have, his.Files[i].Downloading = nil, nil
		}
		a, _ := json.Marshal(mine)
		b, _ := json.Marshal(his)
		if string(a) != string(b) {
			t.Fatalf("%q:\n ours %s\n his  %s", p, a, b)
		}
	}
	if err := alice.Call(ctxT(t), "shares.browse", api.ShareBrowseParams{AsFriend: bID.ID, ShareID: privShare.ID}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("private share as Bob: %v", err)
	}
	if err := alice.Call(ctxT(t), "shares.browse", api.ShareBrowseParams{AsFriend: "RLV-NOPE"}, nil); err == nil {
		t.Fatal("unknown friend accepted")
	}
}

// TestFileListInvalidNames: names that aren't valid UTF-8 can't be sent as
// they are. They're listed escaped, rather than failing the whole list, and
// can be browsed, downloaded and removed like others.
func TestFileListInvalidNames(t *testing.T) {
	alice := startDaemon(t, "")
	bob := startDaemon(t, "")
	// An unpaired surrogate as Go decodes it from a Windows file name, and
	// on Linux just bytes that aren't UTF-8. macOS refuses such names.
	const bad, listed = "caf\xed\xa0\x80", "caf%ED%A0%80"
	films := t.TempDir()
	if err := os.WriteFile(filepath.Join(films, bad+".txt"), []byte("one"), 0o644); err != nil {
		t.Skipf("the file system refuses names that aren't UTF-8: %v", err)
	}
	writeFiles(t, films, map[string]string{"ok.txt": "ok", bad + "/sub/two.txt": "two"})
	share := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	eventually(t, "Alice indexed", func() bool {
		s, _ := shareByID(t, alice, share.ID)
		return s.Files == 3
	})
	aID, _ := befriend(t, alice, bob)
	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 3
	})

	// Bob's copy and Alice's own view show the same names.
	own := func(path string) api.BrowseListing {
		return call[api.BrowseListing](t, alice, "shares.browse", api.ShareBrowseParams{ShareID: share.ID, Path: path})
	}
	his := func(path string) api.BrowseListing { return browse(t, bob, aID.ID, share.ID, path) }
	for who, list := range map[string]func(string) api.BrowseListing{"Alice": own, "Bob": his} {
		if folders, files := names(list("")); !slices.Equal(folders, []string{listed}) ||
			!slices.Equal(files, []string{listed + ".txt", "ok.txt"}) {
			t.Fatalf("%s: root %q %q", who, folders, files)
		}
		if folders, _ := names(list(listed)); !slices.Equal(folders, []string{"sub"}) {
			t.Fatalf("%s: folder %q", who, folders)
		}
		if _, files := names(list(listed + "/sub")); !slices.Equal(files, []string{"two.txt"}) {
			t.Fatalf("%s: subfolder %q", who, files)
		}
	}

	f := his("").Files[0]
	d := call[api.Download](t, bob, "downloads.add", api.DownloadAddParams{Friend: aID.ID, Hash: f.Hash,
		Size: f.Size, Name: f.Name, Dir: t.TempDir()})
	d = waitDownload(t, bob, d.ID, api.DownloadCompleted)
	if filepath.Base(d.Path) != listed+".txt" {
		t.Fatalf("downloaded as %q", d.Path)
	}
	sameContent(t, d.Path, []byte("one"))

	// Its removal reaches Bob in a delta.
	if err := os.Remove(filepath.Join(films, bad+".txt")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "removal at Bob", func() bool {
		_, files := names(his(""))
		return slices.Equal(files, []string{"ok.txt"})
	})
}
