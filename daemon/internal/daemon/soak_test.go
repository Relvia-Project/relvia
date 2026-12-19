// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// TestSoak runs several daemons, all friends, that keep downloading each
// other's files while daemons restart at random. Every download must
// finish with the right content, and stopping the daemons must not leave
// goroutines behind. It runs only with RELVIA_SOAK set to a duration:
//
//	RELVIA_SOAK=10m go test ./internal/daemon -run TestSoak -timeout 30m -v
func TestSoak(t *testing.T) {
	d, err := time.ParseDuration(os.Getenv("RELVIA_SOAK"))
	if err != nil || d <= 0 {
		t.Skip("set RELVIA_SOAK to a duration (e.g. 5m) to run the soak test")
	}
	const n = 4
	baseline := runtime.NumGoroutine()
	rng := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1))
	t.Logf("seed time %v, %d daemons, %v", time.Now(), n, d)

	type node struct {
		home  string
		c     *control.Client
		stop  func()
		id    api.Identity
		share int64
	}
	nodes := make([]*node, n)
	content := map[string][]byte{} // file name → content
	common := randomBytes(2*1024*1024+17, 200)
	for i := range nodes {
		nd := &node{home: t.TempDir()}
		nd.c, nd.stop = startDaemonIn(t, nd.home, "")
		files := map[string]string{"common.bin": string(common)}
		for k := range 6 {
			name := fmt.Sprintf("d%d/f%d.bin", i, k)
			b := randomBytes(rng.IntN(3*1024*1024)+1, byte(i*16+k))
			content[filepath.Base(name)+fmt.Sprint(i)] = b
			files[name] = string(b)
		}
		dir := t.TempDir()
		writeFiles(t, dir, files)
		nd.share = call[api.Share](t, nd.c, "shares.add", api.ShareAddParams{Path: dir}).ID
		dl := filepath.Join(t.TempDir(), "downloads")
		call[api.DownloadSettings](t, nd.c, "downloads.setSettings", api.DownloadSettingsParams{Dir: &dl})
		nd.id = call[api.Identity](t, nd.c, "identity.get", nil)
		nodes[i] = nd
	}
	content["common.bin"] = common
	for i := range nodes {
		for j := i + 1; j < n; j++ {
			befriend(t, nodes[i].c, nodes[j].c)
		}
	}
	for _, nd := range nodes {
		eventually(t, "lists synced", func() bool {
			for _, f := range call[[]api.Friend](t, nd.c, "friends.list", nil) {
				if f.ListState != "synced" || f.SharedFiles != 7 {
					return false
				}
			}
			return true
		})
	}

	type pending struct {
		node int
		id   int64
		want []byte
	}
	var downloads []pending
	deadline := time.Now().Add(d)
	nextRestart := time.Now().Add(20 * time.Second)
	restarts := 0
	for time.Now().Before(deadline) {
		if time.Now().After(nextRestart) {
			i := rng.IntN(n)
			nodes[i].stop()
			nodes[i].c, nodes[i].stop = startDaemonIn(t, nodes[i].home, "")
			restarts++
			nextRestart = time.Now().Add(time.Duration(10+rng.IntN(30)) * time.Second)
			continue
		}
		i, j := rng.IntN(n), rng.IntN(n-1)
		if j >= i {
			j++
		}
		from, to := nodes[j], nodes[i]
		f, ok := friendState(t, to.c, from.id.ID)
		if !ok || f.State != api.FriendOnline || f.ListState != "synced" {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		var l api.BrowseListing
		if err := to.c.Call(ctxT(t), "browse.list", api.BrowseParams{Friend: from.id.ID}, &l); err != nil ||
			len(l.Folders) == 0 {
			continue
		}
		sid := l.Folders[0].ShareID
		var file api.BrowseFile
		if rng.IntN(4) == 0 {
			file = fileByName(t, browse(t, to.c, from.id.ID, sid, ""), "common.bin")
		} else {
			sub := browse(t, to.c, from.id.ID, sid, fmt.Sprintf("d%d", j))
			file = sub.Files[rng.IntN(len(sub.Files))]
		}
		key := file.Name + fmt.Sprint(j)
		if file.Name == "common.bin" {
			key = "common.bin"
		}
		var dl api.Download
		if err := to.c.Call(ctxT(t), "downloads.add", api.DownloadAddParams{Friend: from.id.ID, Hash: file.Hash,
			Size: file.Size, Name: file.Name}, &dl); err != nil {
			t.Fatalf("downloads.add: %v", err)
		}
		downloads = append(downloads, pending{node: i, id: dl.ID, want: content[key]})
		time.Sleep(time.Duration(100+rng.IntN(900)) * time.Millisecond)
	}
	t.Logf("%d downloads, %d restarts; waiting for them to finish", len(downloads), restarts)

	for _, p := range downloads {
		c := nodes[p.node].c
		var got api.Download
		end := time.Now().Add(3 * time.Minute)
		for {
			var ok bool
			got, ok = download(t, c, p.id)
			if ok && got.State == api.DownloadCompleted {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("download %d on daemon %d didn't finish: %+v", p.id, p.node, got)
			}
			time.Sleep(100 * time.Millisecond)
		}
		sameContent(t, got.Path, p.want)
	}

	for _, nd := range nodes {
		nd.stop()
	}
	// Goroutines of the stopped daemons must be gone (a few may still be
	// winding down).
	end := time.Now().Add(15 * time.Second)
	for runtime.NumGoroutine() > baseline+5 {
		if time.Now().After(end) {
			buf := make([]byte, 1<<20)
			t.Fatalf("%d goroutines left after stopping (from %d):\n%s", runtime.NumGoroutine(), baseline,
				buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(100 * time.Millisecond)
	}
}
