// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"math"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
)

func TestMeter(t *testing.T) {
	var m meter
	now := time.Now()
	near := func(what string, want float64) {
		t.Helper()
		if got := m.rate(now); math.Abs(got-want) > want*0.05 {
			t.Errorf("%s: %.0f, want about %.0f", what, got, want)
		}
	}
	run := func(d time.Duration, perSec int64) {
		for end := now.Add(d); now.Before(end); {
			now = now.Add(100 * time.Millisecond)
			m.add(now, perSec/10)
		}
	}
	if m.rate(now) != 0 {
		t.Error("a speed before any bytes")
	}
	run(3*time.Second, 1000)
	near("early", 1000)
	run(30*time.Second, 1000)
	near("steady", 1000)
	run(5*time.Second, 3000)
	if got := m.rate(now); got < 1500 || got > 2500 {
		t.Errorf("5 s after speeding up: %.0f", got)
	}
	run(7*time.Second, 3000)
	near("after speeding up", 3000)
	now = now.Add(5 * time.Second)
	if got := m.rate(now); got < 1000 || got > 2000 {
		t.Errorf("5 s into a stall: %.0f", got)
	}
	now = now.Add(7 * time.Second)
	if got := m.rate(now); got != 0 {
		t.Errorf("stalled: %.0f", got)
	}
	// The pause doesn't drag down the speed after it.
	run(3*time.Second, 1000)
	near("after a pause", 1000)
	m.reset()
	if got := m.rate(now); got != 0 {
		t.Errorf("after a reset: %.0f", got)
	}
}

// TestSlowTransfer: at 100 KiB/s, where the first chunks take most of a
// minute, both sides show the transfer at once and its speed soon after.
func TestSlowTransfer(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	const limit = 100 << 10
	f := alice.addFile("big.bin", randomData(10*index.ChunkSize))
	alice.limits.SetOverall(limit, 0)
	id := bob.download(alice, f, "big.bin")

	eventually(t, "downloading", func() bool { return bob.info(id).Status == StatusDownloading })
	start := time.Now()
	eventually(t, "upload listed", func() bool {
		ups := alice.up.Uploads()
		return len(ups) == 1 && ups[0].Active && ups[0].Bytes > 0
	})
	time.Sleep(time.Until(start.Add(10 * time.Second)))

	in, ups := bob.info(id), alice.up.Uploads()
	if in.DoneBytes != 0 || in.ChunksDone != 0 {
		t.Fatalf("a chunk is done already, so this tests nothing: %+v", in)
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > want/5 {
			t.Errorf("%s %.0f, want about %.0f", what, got, want)
		}
	}
	near("download speed", in.BytesPerSec, limit)
	near("bytes received", float64(in.Receiving), 10*limit)
	if want := f.Size - in.Receiving; in.Left() != want {
		t.Errorf("left %d, want %d", in.Left(), want)
	}
	if len(ups) != 1 || !ups[0].Active {
		t.Fatalf("uploads %+v", ups)
	}
	near("upload speed", ups[0].BytesPerSec, limit)
	near("bytes sent", float64(ups[0].Bytes), 10*limit)
	d, _ := bob.m.Detail(id, 10)
	if len(d.Sources) != 1 {
		t.Fatalf("sources %+v", d.Sources)
	}
	near("source speed", d.Sources[0].BytesPerSec, limit)
}

// TestNoSpeedOnceCompleted: a completed download has no speed, even while
// its run is still finishing up.
func TestNoSpeedOnceCompleted(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	f := alice.addFile("big.bin", randomData(index.ChunkSize))
	bob.complete = make(chan string) // unbuffered: holds the run in Completed
	id := bob.download(alice, f, "big.bin")
	in := bob.waitState(id, StateCompleted)
	bob.m.mu.Lock()
	running := bob.m.jobs[id].running()
	bob.m.mu.Unlock()
	<-bob.complete
	if !running {
		t.Fatal("the run ended already, so this tests nothing")
	}
	if in.BytesPerSec != 0 {
		t.Errorf("completed at %.0f bytes/s", in.BytesPerSec)
	}
}

// TestUploadActiveWhileServing: an upload lasts as long as a request is
// being served, and keeps its byte count.
func TestUploadActiveWhileServing(t *testing.T) {
	n := newNode(t)
	u, f := n.up, found{}
	f.file.RootHash, f.file.Size, f.file.RelPath = make([]byte, 32), 100, "a/b.bin"
	longAgo := func(up *upload) {
		u.mu.Lock()
		up.LastActive = time.Now().Add(-2 * uploadIdle)
		u.mu.Unlock()
	}
	a := u.begin(n.id.ID, f)
	u.sent(a, 10)
	longAgo(a)
	if ups := u.Uploads(); len(ups) != 1 || !ups[0].Active || ups[0].Bytes != 10 || ups[0].Name != "b.bin" {
		t.Fatalf("while serving: %+v", ups)
	}
	if b := u.begin(n.id.ID, f); b != a {
		t.Fatal("a second request started another upload")
	}
	u.end(a)
	u.end(a)
	longAgo(a)
	if ups := u.Uploads(); len(ups) != 1 || ups[0].Active || ups[0].Bytes != 10 {
		t.Fatalf("finished: %+v", ups)
	}
	c := u.begin(n.id.ID, f)
	if c == a {
		t.Fatal("a finished upload was continued")
	}
	// One that never sent anything isn't kept as finished.
	u.end(c)
	longAgo(c)
	if ups := u.Uploads(); len(ups) != 0 {
		t.Fatalf("nothing sent: %+v", ups)
	}
}
