// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

const (
	// newsGap is the longest pause, in seconds, between files that still
	// belong together. A friend's files are announced as they're indexed, so
	// one album arrives over many updates.
	newsGap = 30 * 60
	// newsScan is how many files News reads before it stops looking for
	// more entries: a filter may match hardly any of them.
	newsScan = 500_000
)

// NewsFilter selects new files, as Query does for a search.
type NewsFilter struct {
	Kinds            []search.Kind // empty: all
	MinSize, MaxSize int64         // MaxSize 0: no limit
	Friends          []identity.PeerID
	OnlineOnly       bool
}

func (f *NewsFilter) match(name string, size int64) bool {
	return size >= f.MinSize && (f.MaxSize <= 0 || size <= f.MaxSize) &&
		(len(f.Kinds) == 0 || slices.Contains(f.Kinds, search.KindOf(name)))
}

// NewsEntry is something a friend added: a folder that is new as a whole
// (Below; Dir "" is a whole share), or the new files directly in a folder
// that had others already.
type NewsEntry struct {
	Peer      identity.PeerID
	ShareID   int64
	ShareName string
	Dir       string
	Below     bool
	// The files are those first seen from From to To (Unix seconds).
	From, To int64
	Seen     int64 // the latest of them
	Files    int64 // that match the filter
	Bytes    int64
	Filtered bool // there are others that don't
}

// newsCount counts the new files of a folder.
type newsCount struct {
	all, files, bytes, seen int64
}

func (c *newsCount) add(o newsCount) {
	c.all += o.all
	c.files += o.files
	c.bytes += o.bytes
	c.seen = max(c.seen, o.seen)
}

type newsKey struct {
	peer  identity.PeerID
	share int64
}

// newsBatch is a run of files added to one share, without a pause longer
// than newsGap.
type newsBatch struct {
	from, to int64
	dirs     map[string]*newsCount // files directly in each folder
}

// News lists what friends added lately, latest first: at most limit entries
// with files that match the filter.
func (s *Service) News(ctx context.Context, q NewsFilter, limit int) ([]NewsEntry, error) {
	allowed := s.newsPeers(q)
	out := []NewsEntry{}
	open := map[newsKey]*newsBatch{}
	scanned, last := 0, int64(0)
	err := s.opts.Store.NewFiles(ctx, func(f store.NewFile) (bool, error) {
		if f.Seen != last {
			last = f.Seen
			for k, b := range open {
				if b.from-f.Seen > newsGap {
					out = append(out, s.newsEntries(k, b)...)
					delete(open, k)
				}
			}
		}
		scanned++
		// Every file still to come is older than the entries we have, so
		// once those are enough, only the open batches matter.
		enough := len(out) >= limit || scanned > newsScan
		if enough && len(open) == 0 {
			return false, nil
		}
		if !allowed(f.Peer) {
			return true, nil
		}
		k := newsKey{f.Peer, f.ShareID}
		b := open[k]
		if b == nil {
			if enough {
				return true, nil
			}
			b = &newsBatch{to: f.Seen, dirs: map[string]*newsCount{}}
			open[k] = b
		}
		b.from = f.Seen
		c := b.dirs[f.Dir]
		if c == nil {
			c = &newsCount{}
			b.dirs[f.Dir] = c
		}
		c.all++
		if q.match(f.Name, f.Size) {
			c.files++
			c.bytes += f.Size
			c.seen = max(c.seen, f.Seen)
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	for k, b := range open {
		out = append(out, s.newsEntries(k, b)...)
	}
	slices.SortFunc(out, func(a, b NewsEntry) int {
		return cmp.Or(cmp.Compare(b.Seen, a.Seen), a.Peer.Compare(b.Peer), cmp.Compare(a.ShareID, b.ShareID),
			compareNames(a.Dir, b.Dir))
	})
	return out[:min(limit, len(out))], nil
}

func (s *Service) newsPeers(q NewsFilter) func(identity.PeerID) bool {
	var online []identity.PeerID
	if q.OnlineOnly {
		online = s.opts.Peers.Online()
	}
	return func(p identity.PeerID) bool {
		return (len(q.Friends) == 0 || slices.Contains(q.Friends, p)) &&
			(!q.OnlineOnly || slices.Contains(online, p))
	}
}

// newsEntries turns a batch into entries: each folder is folded into the
// topmost one above it that holds nothing but the batch's files.
func (s *Service) newsEntries(k newsKey, b *newsBatch) []NewsEntry {
	below := map[string]*newsCount{}
	for dir, c := range b.dirs {
		for d := dir; ; d, _ = splitDir(d) {
			t := below[d]
			if t == nil {
				t = &newsCount{}
				below[d] = t
			}
			t.add(*c)
			if d == "" {
				break
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.lists[k.peer]
	if l == nil || l.shares[k.share] == nil {
		return nil // gone meanwhile
	}
	sh := l.shares[k.share]
	whole := func(d string) bool {
		n := sh.dirs[d]
		return n != nil && below[d].all >= n.nfiles
	}
	var out []NewsEntry
	add := func(dir string, c *newsCount, sub bool) {
		if c.files > 0 {
			out = append(out, NewsEntry{Peer: k.peer, ShareID: k.share, ShareName: sh.name, Dir: dir, Below: sub,
				From: b.from, To: b.to, Seen: c.seen, Files: c.files, Bytes: c.bytes, Filtered: c.files < c.all})
		}
	}
	done := map[string]bool{}
	for dir, c := range b.dirs {
		top, found := "", false
		for d := dir; ; d, _ = splitDir(d) {
			if whole(d) {
				top, found = d, true
			}
			if d == "" {
				break
			}
		}
		if !found {
			add(dir, c, false)
		} else if !done[top] {
			done[top] = true
			add(top, below[top], true)
		}
	}
	return out
}

// NewsFiles lists the files of an entry that match the filter: at most
// limit from offset on, and how many there are. RelDir is relative to the
// entry's folder.
func (s *Service) NewsFiles(ctx context.Context, e NewsEntry, q NewsFilter, offset, limit int) ([]TreeFile, int, error) {
	out := []TreeFile{}
	total := 0
	err := s.opts.Store.NewFilesIn(ctx, e.Peer, e.ShareID, e.Dir, e.Below, e.From, e.To,
		func(f store.NewFile) (bool, error) {
			if !q.match(f.Name, f.Size) {
				return true, nil
			}
			total++
			if total > offset && len(out) < limit {
				t := TreeFile{RelDir: strings.TrimPrefix(strings.TrimPrefix(f.Dir, e.Dir), "/"),
					File: File{Name: f.Name, Size: f.Size, Mtime: f.Mtime}}
				copy(t.Hash[:], f.RootHash)
				out = append(out, t)
			}
			return true, nil
		})
	return out, total, err
}
