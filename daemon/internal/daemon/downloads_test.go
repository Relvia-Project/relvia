// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/transfer"
)

func randomBytes(n int, seed byte) []byte {
	b := make([]byte, n)
	rand.NewChaCha8([32]byte{seed}).Read(b)
	return b
}

func download(t *testing.T, c *control.Client, id int64) (api.Download, bool) {
	t.Helper()
	for _, d := range call[api.DownloadList](t, c, "downloads.list", nil).Downloads {
		if d.ID == id {
			return d, true
		}
	}
	return api.Download{}, false
}

func waitDownload(t *testing.T, c *control.Client, id int64, state string) api.Download {
	t.Helper()
	var d api.Download
	eventually(t, "download "+state, func() bool {
		d, _ = download(t, c, id)
		return d.State == state
	})
	return d
}

func fileByName(t *testing.T, l api.BrowseListing, name string) api.BrowseFile {
	t.Helper()
	for _, f := range l.Files {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no %s in %+v", name, l)
	return api.BrowseFile{}
}

func sameContent(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from the original", path)
	}
}

// TestDownloadsEndToEnd is the Phase 4 daemon test: Bob downloads a file
// and a folder from Alice through the control API, the files land in his
// download folder (a share, so they count as files he has), Alice lists the
// upload, and a queued download survives a restart.
func TestDownloadsEndToEnd(t *testing.T) {
	alice := startDaemon(t, "")
	bobHome := t.TempDir()
	bob, stopBob := startDaemonIn(t, bobHome, "")

	films := t.TempDir()
	big := randomBytes(3*1024*1024+4321, 1)
	second := randomBytes(1024*1024+7, 2)
	writeFiles(t, films, map[string]string{
		"big.bin":               string(big),
		"second.bin":            string(second),
		"Show/S1/e1.txt":        "episode one",
		"Show/S1/e2.txt":        "episode two",
		"Show/extra.txt":        "extra",
		"Show/S1/Deep/note.txt": "",
	})
	sh := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: films, Name: "Films"})
	eventually(t, "Alice indexed", func() bool { s, _ := shareByID(t, alice, sh.ID); return s.Files == 6 })
	aID, bID := befriend(t, alice, bob)
	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == 6
	})

	var bobEvents notifications
	bobEvents.attach(bob)
	call[api.SubscribeResult](t, bob, "daemon.subscribe", api.SubscribeParams{Topics: []string{"download"}})

	// The download folder becomes a share of its own, visible to friends.
	dlDir := filepath.Join(t.TempDir(), "Relvia downloads")
	no := false
	st := call[api.DownloadSettings](t, bob, "downloads.setSettings", api.DownloadSettingsParams{Dir: &dlDir, ShareDownloads: &no})
	if st.Dir != dlDir || st.ShareDownloads || st.ShareID == 0 || st.SharePath != dlDir || st.ShareError != "" {
		t.Fatalf("settings %+v", st)
	}
	dlShare, _ := shareByID(t, bob, st.ShareID)
	if dlShare.AllFriends || len(dlShare.Friends) != 0 || dlShare.Name != "Downloads" {
		t.Fatalf("download share %+v", dlShare)
	}
	yes := true
	call[api.DownloadSettings](t, bob, "downloads.setSettings", api.DownloadSettingsParams{ShareDownloads: &yes})
	if s, _ := shareByID(t, bob, st.ShareID); !s.AllFriends {
		t.Fatalf("sharing downloads didn't change the share: %+v", s)
	}

	// One file.
	sid := browse(t, bob, aID.ID, 0, "").Folders[0].ShareID
	f := fileByName(t, browse(t, bob, aID.ID, sid, ""), "big.bin")
	huge := api.DownloadAddParams{Friend: aID.ID, Hash: f.Hash, Size: index.MaxFileSize + 1, Name: "huge.bin"}
	if err := bob.Call(ctxT(t), "downloads.add", huge, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("oversized download: %v", err)
	}
	d := call[api.Download](t, bob, "downloads.add", api.DownloadAddParams{Friend: aID.Fingerprint, Hash: f.Hash,
		Size: f.Size, Name: f.Name})
	if d.Friend != aID.ID || d.Dir != dlDir || d.Chunks != 4 {
		t.Fatalf("added %+v", d)
	}
	d = waitDownload(t, bob, d.ID, api.DownloadCompleted)
	if d.Path != filepath.Join(dlDir, "big.bin") || d.DoneBytes != int64(len(big)) || d.ChunksDone != 4 ||
		d.CompletedAt == nil || d.EtaSeconds != -1 {
		t.Fatalf("completed %+v", d)
	}
	sameContent(t, d.Path, big)
	// The manager's state changes before the event is sent, so polling
	// can see the completion before the event has arrived.
	eventually(t, "a download.state event for the completion", func() bool {
		return bobEvents.has(func(m string, p json.RawMessage) bool {
			var ev api.Download
			return m == "download.state" && json.Unmarshal(p, &ev) == nil && ev.ID == d.ID &&
				ev.State == api.DownloadCompleted
		})
	})
	// Indexed at once, without hashing it again: Alice's file shows as had.
	eventually(t, "marked as had", func() bool {
		h := fileByName(t, browse(t, bob, aID.ID, sid, ""), "big.bin").Have
		return h != nil && h.ShareID == st.ShareID && h.Path == "big.bin"
	})
	// Bob has a copy of one of Alice's files now; it counts once for both.
	inAll := call[api.NetworkSize](t, alice, "stats.network", nil)
	if inAll.Files == 0 || inAll.Bytes < int64(len(big)) {
		t.Fatalf("Alice's network size %+v", inAll)
	}
	if n := call[api.NetworkSize](t, bob, "stats.network", nil); n != inAll {
		t.Fatalf("Bob's network size %+v, Alice's %+v", n, inAll)
	}
	// Both count it.
	if s := call[api.Stats](t, bob, "stats.get", nil); s.ReceivedBytes != int64(len(big)) || s.SentBytes != 0 || s.Since.IsZero() {
		t.Fatalf("Bob's statistics %+v", s)
	}
	eventually(t, "Alice counted what she sent", func() bool {
		s := call[api.Stats](t, alice, "stats.get", nil)
		return s.SentBytes == int64(len(big)) && s.ReceivedBytes == 0
	})
	// Alice sees the upload.
	ups := call[api.UploadsEvent](t, alice, "uploads.list", nil)
	if len(ups.Uploads) != 1 || ups.Uploads[0].Friend != bID.ID || ups.Uploads[0].Bytes != int64(len(big)) ||
		ups.Uploads[0].ShareName != "Films" || ups.Uploads[0].Path != "big.bin" {
		t.Fatalf("uploads %+v", ups)
	}

	// A folder, with its structure.
	res := call[api.DownloadAddFolderResult](t, bob, "downloads.addFolder", api.DownloadAddFolderParams{
		Friend: aID.ID, ShareID: sid, Path: "Show"})
	if res.Files != 4 || res.Group.Name != "Show" || res.Bytes != int64(len("episode one")*2+len("extra")) {
		t.Fatalf("folder %+v", res)
	}
	list := call[api.DownloadList](t, bob, "downloads.list", nil)
	if len(list.Groups) != 1 || list.Groups[0].ID != res.Group.ID {
		t.Fatalf("groups %+v", list.Groups)
	}
	for _, d := range list.Downloads {
		if d.GroupID == res.Group.ID {
			waitDownload(t, bob, d.ID, api.DownloadCompleted)
		}
	}
	for rel, want := range map[string]string{"S1/e1.txt": "episode one", "S1/e2.txt": "episode two",
		"extra.txt": "extra", "S1/Deep/note.txt": ""} {
		sameContent(t, filepath.Join(dlDir, "Show", filepath.FromSlash(rel)), []byte(want))
	}

	// Elsewhere than the download folder: assembled there, not indexed.
	other := t.TempDir()
	e := fileByName(t, browse(t, bob, aID.ID, sid, "Show"), "extra.txt")
	d2 := call[api.Download](t, bob, "downloads.add", api.DownloadAddParams{Friend: aID.ID, Hash: e.Hash,
		Size: e.Size, Name: e.Name, Dir: other})
	d2 = waitDownload(t, bob, d2.ID, api.DownloadCompleted)
	if d2.Path != filepath.Join(other, "extra.txt") {
		t.Fatalf("elsewhere: %s", d2.Path)
	}
	if _, err := os.Stat(filepath.Join(other, transfer.IncompleteDir)); !os.IsNotExist(err) {
		t.Fatalf("incomplete folder left in %s", other)
	}

	// Clearing drops finished downloads (and the group) from the list only.
	call[bool](t, bob, "downloads.clear", nil)
	if l := call[api.DownloadList](t, bob, "downloads.list", nil); len(l.Downloads) != 0 || len(l.Groups) != 0 {
		t.Fatalf("after clear: %+v", l)
	}
	sameContent(t, filepath.Join(dlDir, "big.bin"), big)

	// Queued, then the daemon restarts: it carries on afterwards. Adding
	// the same file again returns the same download.
	g := fileByName(t, browse(t, bob, aID.ID, sid, ""), "second.bin")
	add := api.DownloadAddParams{Friend: aID.ID, Hash: g.Hash, Size: g.Size, Name: g.Name, Sequential: true}
	d3 := call[api.Download](t, bob, "downloads.add", add)
	if !d3.Sequential {
		t.Fatal("not sequential")
	}
	if again := call[api.Download](t, bob, "downloads.add", add); again.ID != d3.ID {
		if again.State != api.DownloadCompleted || d3.State != api.DownloadCompleted {
			t.Fatalf("added twice: %d and %d", d3.ID, again.ID)
		}
	}
	before := call[api.Stats](t, bob, "stats.get", nil)
	stopBob()
	bob, _ = startDaemonIn(t, bobHome, "")
	if s := call[api.Stats](t, bob, "stats.get", nil); s.ReceivedBytes < before.ReceivedBytes || !s.Since.Equal(before.Since) {
		t.Fatalf("statistics after a restart %+v, before %+v", s, before)
	}
	d3 = waitDownload(t, bob, d3.ID, api.DownloadCompleted)
	sameContent(t, d3.Path, second)
	if !d3.Sequential {
		t.Fatal("sequential lost on restart")
	}
	call[bool](t, bob, "downloads.setSequential", api.DownloadSequentialParams{IDs: []int64{d3.ID}})

	// Errors.
	if err := bob.Call(ctxT(t), "downloads.pause", api.DownloadIDsParams{IDs: []int64{999}}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("pause unknown: %v", err)
	}
	if err := bob.Call(ctxT(t), "downloads.add", api.DownloadAddParams{Friend: aID.ID, Hash: "zz", Name: "x"}, nil); err == nil {
		t.Fatal("bad hash accepted")
	}
	if err := bob.Call(ctxT(t), "downloads.addFolder", api.DownloadAddFolderParams{Friend: aID.ID, ShareID: sid, Path: "nope"}, nil); rpcCode(err) != control.CodeNotFound {
		t.Fatalf("missing folder: %v", err)
	}
}

// TestBigChangeOneEvent: pausing more downloads at once than
// maxStateEvents sends one download.listChanged instead of a download.state
// per download (thousands of those would overflow a session's queue); a
// change to a few still sends their states.
func TestBigChangeOneEvent(t *testing.T) {
	alice, stopAlice := startDaemonIn(t, t.TempDir(), "")
	bob := startDaemon(t, "")
	const n = maxStateEvents * 3
	files := map[string]string{}
	for i := range n {
		files[fmt.Sprintf("Album/%03d.txt", i)] = fmt.Sprintf("track %d", i)
	}
	dir := t.TempDir()
	writeFiles(t, dir, files)
	sh := call[api.Share](t, alice, "shares.add", api.ShareAddParams{Path: dir, Name: "Music"})
	eventually(t, "Alice indexed", func() bool { s, _ := shareByID(t, alice, sh.ID); return s.Files == n })
	aID, _ := befriend(t, alice, bob)
	eventually(t, "Bob has Alice's list", func() bool {
		f, _ := friendState(t, bob, aID.ID)
		return f.ListState == "synced" && f.SharedFiles == n
	})
	sid := browse(t, bob, aID.ID, 0, "").Folders[0].ShareID
	// Alice goes offline, so the downloads wait.
	stopAlice()
	eventually(t, "Alice offline", func() bool { f, _ := friendState(t, bob, aID.ID); return f.State == "offline" })
	res := call[api.DownloadAddFolderResult](t, bob, "downloads.addFolder", api.DownloadAddFolderParams{
		Friend: aID.ID, ShareID: sid, Path: "Album"})
	if res.Files != n {
		t.Fatalf("folder %+v", res)
	}

	var events notifications
	events.attach(bob)
	call[api.SubscribeResult](t, bob, "daemon.subscribe", api.SubscribeParams{Topics: []string{"download"}})
	stateEvent := func(state string) func(string, json.RawMessage) bool {
		return func(m string, p json.RawMessage) bool {
			var ev api.DownloadStateEvent
			return m == "download.state" && json.Unmarshal(p, &ev) == nil && ev.State == state
		}
	}
	call[bool](t, bob, "downloads.pause", api.DownloadIDsParams{Groups: []int64{res.Group.ID}})
	// Sent before the call returns.
	if !events.has(func(m string, _ json.RawMessage) bool { return m == "download.listChanged" }) {
		t.Fatal("no download.listChanged for pausing the folder")
	}
	if events.has(stateEvent(api.DownloadPaused)) {
		t.Fatal("download.state events for pausing the folder")
	}
	list := call[api.DownloadList](t, bob, "downloads.list", nil)
	if len(list.Downloads) != n {
		t.Fatalf("%d downloads", len(list.Downloads))
	}
	for _, d := range list.Downloads {
		if d.State != api.DownloadPaused {
			t.Fatalf("not paused: %+v", d)
		}
	}

	// Two: their own events.
	two := []int64{list.Downloads[0].ID, list.Downloads[1].ID}
	call[bool](t, bob, "downloads.resume", api.DownloadIDsParams{IDs: two})
	for _, id := range two {
		if !events.has(func(m string, p json.RawMessage) bool {
			var ev api.DownloadStateEvent
			return stateEvent(api.DownloadQueued)(m, p) && json.Unmarshal(p, &ev) == nil && ev.ID == id
		}) {
			t.Fatalf("no download.state for resuming %d", id)
		}
	}
}

// TestSwarmEndToEnd: Bob downloads a file both Alice and Carol have, from
// both at once (their uploads capped so it takes a moment), and the detail
// shows both sources and a chunk map. Speed limit settings round-trip.
func TestSwarmEndToEnd(t *testing.T) {
	// Alice's uploads wait at a gate (closed at the end, so none are left
	// held when the daemons stop): one chunk at a time while it's shut.
	gate := make(chan struct{})
	var openGate sync.Once
	open := func() { openGate.Do(func() { close(gate) }) }
	defer open()
	alice, _ := startDaemonWith(t, t.TempDir(), "", func(o *Options) { o.beforeChunk = func() { <-gate } })
	bob, carol := startDaemon(t, ""), startDaemon(t, "")
	data := randomBytes(12*1024*1024, 3)
	for _, c := range []*control.Client{alice, carol} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"big.bin": string(data)})
		sh := call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: dir, Name: "Films"})
		eventually(t, "indexed", func() bool { s, _ := shareByID(t, c, sh.ID); return s.Files == 1 })
		limit, slots := int64(3<<20), 4
		st := call[api.DownloadSettings](t, c, "downloads.setSettings",
			api.DownloadSettingsParams{UploadLimit: &limit, UploadSlots: &slots})
		if st.UploadLimit != limit || st.UploadSlots != slots || st.DownloadLimit != 0 {
			t.Fatalf("settings %+v", st)
		}
	}
	aID, _ := befriend(t, alice, bob)
	cID, _ := befriend(t, carol, bob)
	for _, id := range []string{aID.ID, cID.ID} {
		eventually(t, "Bob has the list", func() bool {
			f, _ := friendState(t, bob, id)
			return f.ListState == "synced" && f.SharedFiles == 1
		})
	}

	// Per-friend limits are kept with the friend.
	down := int64(64 << 20)
	f := call[api.Friend](t, bob, "friends.setLimits", api.FriendLimitsParams{ID: aID.ID, DownloadLimit: &down})
	if f.DownloadLimit != down || f.UploadLimit != 0 {
		t.Fatalf("limits %+v", f)
	}
	if f, _ := friendState(t, bob, aID.ID); f.DownloadLimit != down {
		t.Fatalf("friends.list: %+v", f)
	}

	sid := browse(t, bob, aID.ID, 0, "").Folders[0].ShareID
	bf := fileByName(t, browse(t, bob, aID.ID, sid, ""), "big.bin")
	d := call[api.Download](t, bob, "downloads.add", api.DownloadAddParams{Friend: aID.ID, Hash: bf.Hash,
		Size: bf.Size, Name: bf.Name})
	// Both friends must take part: let one of Alice's chunks through, then
	// hold her until Carol has sent some too. Otherwise Bob can finish
	// from Alice before Carol becomes a source (under -race, say).
	uploaded := func(c *control.Client) bool {
		ups := call[api.UploadsEvent](t, c, "uploads.list", nil)
		return len(ups.Uploads) == 1 && ups.Uploads[0].Bytes > 0
	}
	select {
	case gate <- struct{}{}:
	case <-time.After(30 * time.Second):
		t.Fatal("Bob never asked Alice for a chunk")
	}
	eventually(t, "Alice sent a chunk", func() bool { return uploaded(alice) })
	eventually(t, "Carol sent a chunk", func() bool { return uploaded(carol) })
	open()
	var det api.DownloadDetail
	eventually(t, "two sources", func() bool {
		det = call[api.DownloadDetail](t, bob, "downloads.detail", api.DownloadDetailParams{ID: d.ID, Cells: 6})
		return det.Download.Sources == 2 || det.Download.State == api.DownloadCompleted
	})
	if det.Download.State != api.DownloadCompleted {
		if len(det.Sources) != 2 || det.Cells != 6 || len(det.Map) != 8 { // 6 bytes of base64
			t.Fatalf("detail %+v", det)
		}
	}
	d = waitDownload(t, bob, d.ID, api.DownloadCompleted)
	sameContent(t, d.Path, data)
	for _, c := range []*control.Client{alice, carol} {
		if ups := call[api.UploadsEvent](t, c, "uploads.list", nil); len(ups.Uploads) != 1 || ups.Uploads[0].Bytes == 0 {
			t.Fatalf("uploads %+v", ups)
		}
	}
	if err := bob.Call(ctxT(t), "downloads.detail", api.DownloadDetailParams{ID: 999}, nil); err == nil {
		t.Fatal("detail of an unknown download")
	}
}

// TestAltLimits: the alternate limits and their schedule are kept across
// restarts, and altActive follows the schedule.
func TestAltLimits(t *testing.T) {
	home := t.TempDir()
	c, stop := startDaemonIn(t, home, "")
	st := call[api.DownloadSettings](t, c, "downloads.getSettings", nil)
	if st.Schedule.Enabled || st.Schedule.From != 9*60 || len(st.Schedule.Days) != 5 || st.AltActive {
		t.Fatalf("defaults %+v", st)
	}
	up, down := int64(100<<10), int64(1<<20)
	all := api.LimitSchedule{Enabled: true, From: 0, To: 0, Days: []int{0, 1, 2, 3, 4, 5, 6}}
	st = call[api.DownloadSettings](t, c, "downloads.setSettings",
		api.DownloadSettingsParams{AltUploadLimit: &up, AltDownloadLimit: &down, Schedule: &all})
	if !st.AltActive || st.AltUploadLimit != up || st.AltDownloadLimit != down {
		t.Fatalf("after set %+v", st)
	}
	bad := api.LimitSchedule{Enabled: true, From: 24 * 60, Days: []int{1}}
	if err := c.Call(ctxT(t), "downloads.setSettings", api.DownloadSettingsParams{Schedule: &bad}, nil); rpcCode(err) != control.CodeInvalidParams {
		t.Fatalf("bad schedule: %v", err)
	}
	stop()
	c, _ = startDaemonIn(t, home, "")
	st = call[api.DownloadSettings](t, c, "downloads.getSettings", nil)
	if !st.AltActive || st.AltDownloadLimit != down || !st.Schedule.Enabled || len(st.Schedule.Days) != 7 {
		t.Fatalf("after restart %+v", st)
	}
	none := api.LimitSchedule{Enabled: true, From: 0, To: 0, Days: []int{}}
	if st = call[api.DownloadSettings](t, c, "downloads.setSettings", api.DownloadSettingsParams{Schedule: &none}); st.AltActive {
		t.Fatalf("no days %+v", st)
	}
}

// Adding a file that's already on its way to the same folder returns that
// download, whichever of the content's downloads it is.
func TestDownloadAddTwice(t *testing.T) {
	alice := startDaemon(t, "")
	bob := startDaemon(t, "")
	aID, _ := befriend(t, alice, bob)
	// Content Alice doesn't have: the downloads wait.
	add := func(dir string) api.Download {
		return call[api.Download](t, bob, "downloads.add", api.DownloadAddParams{Friend: aID.ID,
			Hash: strings.Repeat("ab", 32), Size: 1000, Name: "x.bin", Dir: dir})
	}
	a, b := t.TempDir(), t.TempDir()
	first, second := add(a), add(b)
	if first.ID == second.ID {
		t.Fatal("another folder got the same download")
	}
	if again := add(b); again.ID != second.ID {
		t.Fatalf("queued again for %s: %d, not %d", b, again.ID, second.ID)
	}
	if again := add(a); again.ID != first.ID {
		t.Fatalf("queued again for %s: %d, not %d", a, again.ID, first.ID)
	}
}

// TestDownloadSettingsAtomic checks that a change which can't be stored in
// full changes nothing, stored or running.
func TestDownloadSettingsAtomic(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	before := call[api.DownloadSettings](t, c, "downloads.getSettings", nil)
	refuseSetting(t, dir, settingUploadLimit)
	share, limit := !before.ShareDownloads, before.UploadLimit+1000
	var out api.DownloadSettings
	if err := c.Call(ctxT(t), "downloads.setSettings", api.DownloadSettingsParams{ShareDownloads: &share, UploadLimit: &limit}, &out); err == nil {
		t.Fatal("no error")
	}
	check := func(what string) {
		got := call[api.DownloadSettings](t, c, "downloads.getSettings", nil)
		if got.ShareDownloads != before.ShareDownloads || got.UploadLimit != before.UploadLimit {
			t.Fatalf("%s settings changed: %+v", what, got)
		}
	}
	check("running")
	stop()
	c, _ = startDaemonIn(t, dir, "")
	check("stored")
}
