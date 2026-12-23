// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"bytes"
	"context"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

func TestDownloads(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	src := identity.PeerID{7}
	now := time.Unix(1_700_000_000, 0)
	single := []Download{{RootHash: []byte("h1"), Size: 10, Name: "a.mkv", Dir: "/dl", PartPath: "/dl/.p/1",
		Source: src, AddedAt: now}}
	if err := s.AddDownloads(ctx, nil, single); err != nil {
		t.Fatal(err)
	}
	g := &DownloadGroup{Name: "Show", Dir: "/dl", AddedAt: now}
	folder := []Download{
		{RootHash: []byte("h2"), Size: 20, Name: "e1.mkv", RelDir: "S1", Dir: "/dl/Show/S1", PartPath: "p2", Source: src, AddedAt: now},
		{RootHash: []byte("h3"), Size: 30, Name: "e2.mkv", RelDir: "S1", Dir: "/dl/Show/S1", PartPath: "p3", Source: src, AddedAt: now},
	}
	if err := s.AddDownloads(ctx, g, folder); err != nil {
		t.Fatal(err)
	}
	if g.ID == 0 || folder[0].GroupID != g.ID || folder[1].Position != 3 || single[0].Position != 1 {
		t.Fatalf("ids: group %d, %+v", g.ID, folder)
	}

	if err := s.SetDownloadHashes(ctx, single[0].ID, []byte("hashes")); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDownloadProgress(ctx, single[0].ID, []byte{0b101}, 7); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDownloadState(ctx, []int64{folder[0].ID}, DownloadPaused, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDownloadPositions(ctx, []int64{folder[1].ID, single[0].ID, folder[0].ID}); err != nil {
		t.Fatal(err)
	}
	all, err := s.Downloads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != folder[1].ID || all[1].ID != single[0].ID {
		t.Fatalf("order: %+v", all)
	}
	d := all[1]
	if !d.HasHashes || !bytes.Equal(d.Have, []byte{0b101}) || d.DoneBytes != 7 || d.Source != src ||
		d.State != DownloadQueued || !d.AddedAt.Equal(now) || d.Name != "a.mkv" {
		t.Fatalf("single: %+v", d)
	}
	if all[2].State != DownloadPaused || all[2].RelDir != "S1" || all[2].HasHashes {
		t.Fatalf("paused: %+v", all[2])
	}
	if h, _ := s.DownloadHashes(ctx, d.ID); string(h) != "hashes" {
		t.Fatalf("hashes %q", h)
	}

	if err := s.CompleteDownload(ctx, d.ID, "/dl/a.mkv", now); err != nil {
		t.Fatal(err)
	}
	all, _ = s.Downloads(ctx)
	if c := all[1]; c.State != DownloadCompleted || c.Path != "/dl/a.mkv" || c.HasHashes || c.Have != nil ||
		c.DoneBytes != 10 || !c.CompletedAt.Equal(now) {
		t.Fatalf("completed: %+v", c)
	}

	// Deleting a group's last download deletes the group.
	if err := s.DeleteDownloads(ctx, []int64{folder[0].ID}); err != nil {
		t.Fatal(err)
	}
	if gs, _ := s.DownloadGroups(ctx); len(gs) != 1 || gs[0].Name != "Show" {
		t.Fatalf("groups %+v", gs)
	}
	if err := s.DeleteDownloads(ctx, []int64{folder[1].ID}); err != nil {
		t.Fatal(err)
	}
	if gs, _ := s.DownloadGroups(ctx); len(gs) != 0 {
		t.Fatalf("groups left: %+v", gs)
	}
}

func TestContentLookups(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, _ := s.AddShare(ctx, Share{Path: "/a", Name: "A", AllFriends: true, CreatedAt: time.Now()})
	hash := bytes.Repeat([]byte{1}, 32)
	if _, err := s.PutFiles(ctx, []IndexedFile{
		{ShareID: a, RelPath: "x/f.bin", Size: 5, MtimeNs: 1, RootHash: hash, ChunkHashes: []byte("c")},
		{ShareID: a, RelPath: "g.bin", Size: 6, MtimeNs: 1, RootHash: hash, ChunkHashes: []byte("d")},
	}); err != nil {
		t.Fatal(err)
	}
	fs, err := s.ContentFiles(ctx, hash, 5)
	if err != nil || len(fs) != 1 || fs[0].RelPath != "x/f.bin" || string(fs[0].ChunkHashes) != "c" {
		t.Fatalf("content files %+v %v", fs, err)
	}

	p1, p2 := identity.PeerID{1}, identity.PeerID{2}
	for _, p := range []identity.PeerID{p1, p2} {
		if err := s.ApplyRemoteChanges(ctx, p, []RemoteChange{{RemoteFile: RemoteFile{ShareID: 1, Dir: "", Name: "f",
			Size: 5, RootHash: hash}}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RemoteHolders(ctx, hash, 5)
	if err != nil || len(got) != 2 {
		t.Fatalf("holders %v %v", got, err)
	}
	if got, _ := s.RemoteHolders(ctx, hash, 6); len(got) != 0 {
		t.Fatalf("wrong size matched: %v", got)
	}
}
