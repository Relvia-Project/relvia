// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// Finding the files that have only one copy (see internal/store) means
// looking up every file of a list, so the result is kept: totals per folder
// that has any. It's calculated again when a list or our index has changed,
// but not so often that a busy network keeps the disk busy.
const (
	// A result is used for this many times as long as it took to
	// calculate, even if something changed since, up to onlyMaxHold.
	onlyHoldFactor = 20
	onlyMaxHold    = time.Minute
	// onlyForget is how long an unused result is kept.
	onlyForget = 10 * time.Minute
	// onlyWait is how long a request waits for a calculation. Clients give
	// up on a call after 30 seconds.
	onlyWait = 20 * time.Second
)

// ErrNotReady is returned when a calculation takes longer than a request
// should. It goes on, so ask again.
var ErrNotReady = errors.New("still calculating")

// onlyCopies holds the results by what they're about: "" for our shares, a
// friend, or totalsKey.
type onlyCopies struct {
	wait    time.Duration // how long a request waits before ErrNotReady
	flight  singleflight.Group
	mu      sync.Mutex
	results map[string]*onlyResult
}

const totalsKey = "totals"

type onlyResult struct {
	value any
	basis string // the lists and index it was made from
	done  time.Time
	used  time.Time
	took  time.Duration
}

// onlyBasis identifies the state of our index and of every friend's list.
func (s *Service) onlyBasis(ctx context.Context) (string, error) {
	rev, err := s.opts.Store.Revision(ctx)
	if err != nil {
		return "", err
	}
	var parts []string
	for _, sh := range s.opts.Shares() {
		parts = append(parts, fmt.Sprint("share ", sh.ID))
	}
	s.mu.Lock()
	for p, l := range s.lists {
		parts = append(parts, fmt.Sprintf("list %x %d %d %x %d %d", p[:], l.gen, l.rev, l.view, l.files, l.bytes))
	}
	s.mu.Unlock()
	slices.Sort(parts)
	return fmt.Sprint(rev, ";", strings.Join(parts, ";")), nil
}

// calculate returns the result for key, from fn unless there's one that will
// do. Requests made meanwhile share one calculation.
func (s *Service) calculate(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	basis, err := s.onlyBasis(ctx)
	if err != nil {
		return nil, err
	}
	o := &s.only
	now := time.Now()
	o.mu.Lock()
	for k, r := range o.results {
		if k != key && now.Sub(r.used) > onlyForget {
			delete(o.results, k)
		}
	}
	if r := o.results[key]; r != nil && (r.basis == basis || now.Sub(r.done) < min(onlyHoldFactor*r.took, onlyMaxHold)) {
		r.used = now
		o.mu.Unlock()
		return r.value, nil
	}
	o.mu.Unlock()
	ch := o.flight.DoChan(key, func() (any, error) {
		// Not the request's context: others wait for it too, and it goes
		// on when they stop waiting. The basis is from before reading, so a
		// change meanwhile makes it out of date.
		basis, err := s.onlyBasis(s.ctx)
		if err != nil {
			return nil, err
		}
		start := time.Now()
		v, err := fn(s.ctx)
		if err != nil {
			return nil, err
		}
		done := time.Now()
		o.mu.Lock()
		o.results[key] = &onlyResult{value: v, basis: basis, done: done, used: done, took: done.Sub(start)}
		o.mu.Unlock()
		return v, nil
	})
	timer := time.NewTimer(o.wait)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.Val, r.Err
	case <-timer.C:
		return nil, ErrNotReady
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) ownOnlyDirs(ctx context.Context) (map[int64][]store.DirTotals, error) {
	v, err := s.calculate(ctx, "", func(ctx context.Context) (any, error) { return s.opts.Store.OwnOnlyDirs(ctx) })
	if err != nil {
		return nil, err
	}
	return v.(map[int64][]store.DirTotals), nil
}

func (s *Service) remoteOnlyDirs(ctx context.Context, p identity.PeerID) (map[int64][]store.DirTotals, error) {
	v, err := s.calculate(ctx, string(p[:]), func(ctx context.Context) (any, error) {
		return s.opts.Store.RemoteOnlyDirs(ctx, p)
	})
	if err != nil {
		return nil, err
	}
	return v.(map[int64][]store.DirTotals), nil
}

// OwnOnlyTotals counts the files in our shares that no friend shares a copy
// of with us, and their bytes. Files with the same content count once.
func (s *Service) OwnOnlyTotals(ctx context.Context) (files, bytes int64, err error) {
	v, err := s.calculate(ctx, totalsKey, func(ctx context.Context) (any, error) {
		files, bytes, err := s.opts.Store.OwnOnlyTotals(ctx)
		return [2]int64{files, bytes}, err
	})
	if err != nil {
		return 0, 0, err
	}
	t := v.([2]int64)
	return t[0], t[1], nil
}

// addOnlyShare adds a share to a list of shares, if it has only copies.
func (l *Listing) addOnlyShare(id int64, name string, dirs []store.DirTotals) {
	if len(dirs) == 0 {
		return
	}
	f := Folder{ShareID: id, Name: name}
	for _, d := range dirs {
		f.Files += d.Files
		f.Bytes += d.Bytes
		f.HasFolders = f.HasFolders || d.Dir != ""
	}
	l.Folders = append(l.Folders, f)
}

// BrowseOnly is Browse for the files of which this friend has the only copy:
// nobody else shares one with us, and we have none. Folders without any are
// left out, and the totals are of those files.
func (s *Service) BrowseOnly(ctx context.Context, p identity.PeerID, shareID int64, path string,
	offset, limit int) (Listing, error) {
	path = strings.Trim(path, "/")
	out := Listing{ShareID: shareID, Path: path, Folders: []Folder{}, Files: []File{}}
	names := map[int64]string{}
	s.mu.Lock()
	found := shareID == 0
	if l := s.lists[p]; l != nil {
		for _, sh := range l.shares {
			names[sh.id] = sh.name
			if sh.id == shareID {
				_, found = sh.dirs[path]
			}
		}
	}
	s.mu.Unlock()
	if !found {
		return out, ErrNotFound
	}
	dirs, err := s.remoteOnlyDirs(ctx, p)
	if err != nil {
		return out, err
	}
	if shareID == 0 {
		for id, name := range names {
			out.addOnlyShare(id, name, dirs[id])
		}
		out.pageShares(offset, limit)
		return out, nil
	}
	out.ShareName = names[shareID]
	files, err := s.opts.Store.RemoteOnlyFiles(ctx, p, shareID, path, false, -1)
	if err != nil {
		return out, err
	}
	list := make([]store.ListFile, len(files))
	for i, f := range files {
		list[i] = store.ListFile{Name: f.Name, Size: f.Size, Mtime: f.Mtime, RootHash: f.RootHash}
	}
	out.fill(dirs[shareID], path, list, offset, limit)
	return out, nil
}

// TreeOnly is Tree for the files of which this friend has the only copy.
func (s *Service) TreeOnly(ctx context.Context, p identity.PeerID, shareID int64, path string,
	limit int) ([]TreeFile, string, error) {
	path = strings.Trim(path, "/")
	s.mu.Lock()
	name, found := "", false
	if l := s.lists[p]; l != nil {
		if sh := l.shares[shareID]; sh != nil {
			name = sh.name
			_, found = sh.dirs[path]
		}
	}
	s.mu.Unlock()
	if !found {
		return nil, "", ErrNotFound
	}
	files, err := s.opts.Store.RemoteOnlyFiles(ctx, p, shareID, path, true, limit+1)
	if err != nil {
		return nil, "", err
	}
	if len(files) > limit {
		return nil, "", ErrTooMany
	}
	out := make([]TreeFile, len(files))
	for i, f := range files {
		rel := f.Dir
		if path != "" {
			rel = strings.TrimPrefix(strings.TrimPrefix(f.Dir, path), "/")
		}
		out[i] = TreeFile{RelDir: rel, File: File{Name: f.Name, Size: f.Size, Mtime: f.Mtime}}
		copy(out[i].Hash[:], f.RootHash)
	}
	slices.SortFunc(out, func(a, b TreeFile) int {
		return cmp.Or(compareNames(a.RelDir, b.RelDir), compareNames(a.Name, b.Name))
	})
	return out, name, nil
}
