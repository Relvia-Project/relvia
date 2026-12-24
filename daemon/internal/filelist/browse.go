// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"bytes"
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
)

// ErrNotFound is returned for an unknown share or folder.
var ErrNotFound = errors.New("no such folder")

// Info summarizes our copy of a friend's list.
type Info struct {
	State    string
	Error    string
	Files    int64
	Bytes    int64
	Shares   int
	SyncedAt time.Time
}

// Info returns the state of a friend's list.
func (s *Service) Info(p identity.PeerID) Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.lists[p]
	if !ok {
		return Info{State: StateNone}
	}
	return Info{State: l.state, Error: l.err, Files: l.files, Bytes: l.bytes, Shares: len(l.shares),
		SyncedAt: l.syncedAt}
}

// Folder is a subfolder (or, at the top, a share) in a listing.
type Folder struct {
	ShareID    int64
	Name       string
	Files      int64 // in it and below
	Bytes      int64
	HasFolders bool
}

// File is a file in a listing.
type File struct {
	Name  string
	Size  int64
	Mtime int64
	Hash  [32]byte
}

// Listing is one page of the content of a folder of a friend's share.
type Listing struct {
	ShareID   int64 // 0 at the top, which lists the shares as folders
	ShareName string
	Path      string
	Folders   []Folder
	Files     []File
	Total     int // folders and files in the whole folder
}

// Browse lists a folder of a friend's share; shareID 0 lists their shares.
// Names are sorted case-insensitively, folders before files, and the
// listing holds limit of them (no more than there are) from offset on.
func (s *Service) Browse(p identity.PeerID, shareID int64, path string, offset, limit int) (Listing, error) {
	path = strings.Trim(path, "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.lists[p]
	out := Listing{ShareID: shareID, Path: path, Folders: []Folder{}, Files: []File{}}
	if shareID == 0 {
		if l != nil {
			for _, sh := range l.shares {
				root := sh.dirs[""]
				out.Folders = append(out.Folders, Folder{ShareID: sh.id, Name: sh.name, Files: root.nfiles,
					Bytes: root.nbytes, HasFolders: len(root.subdirs) > 0})
			}
		}
		out.pageShares(offset, limit)
		return out, nil
	}
	if l == nil {
		return out, ErrNotFound
	}
	sh, ok := l.shares[shareID]
	if !ok {
		return out, ErrNotFound
	}
	d, ok := sh.dirs[path]
	if !ok {
		return out, ErrNotFound
	}
	out.ShareName = sh.name
	dirs, files := d.dirNames(), d.fileNames()
	out.Total = len(dirs) + len(files)
	start := min(offset, out.Total)
	end := start + min(limit, out.Total-start)
	nd := len(dirs)
	for _, name := range dirs[min(start, nd):min(end, nd)] {
		sub := name
		if path != "" {
			sub = path + "/" + name
		}
		n := sh.dirs[sub] // never nil: dir and prune keep them in step
		out.Folders = append(out.Folders, Folder{ShareID: shareID, Name: name, Files: n.nfiles, Bytes: n.nbytes,
			HasFolders: len(n.subdirs) > 0})
	}
	for _, name := range files[max(start, nd)-nd : max(end, nd)-nd] {
		// Every name has its document: applyLocked replaces pendingID
		// before it lets go of the lock.
		doc, _ := s.ix.Doc(d.files[name])
		out.Files = append(out.Files, File{Name: name, Size: doc.Size, Mtime: doc.Mtime, Hash: doc.Hash})
	}
	return out, nil
}

func compareNames(a, b string) int {
	if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// sortedNames returns the keys of m in browsing order (compareNames), with
// each name lowered once rather than in every comparison.
func sortedNames[V any](m map[string]V) []string {
	type key struct{ lower, name string }
	keys := make([]key, 0, len(m))
	for name := range m {
		keys = append(keys, key{strings.ToLower(name), name})
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := strings.Compare(a.lower, b.lower); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.name
	}
	return out
}

func sortFolders(f []Folder) {
	slices.SortFunc(f, func(a, b Folder) int {
		if c := compareNames(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.ShareID, b.ShareID)
	})
}

// Query is a search over friends' lists.
type Query struct {
	search.Query
	// Friends limits the search to these friends (empty: everyone).
	Friends []identity.PeerID
	// OnlineOnly skips friends who aren't connected.
	OnlineOnly bool
}

// Location is one copy of a found file.
type Location struct {
	Peer      identity.PeerID
	ShareID   int64
	ShareName string
	Dir       string
	Name      string
	Mtime     int64
}

// Result is a found file: every copy with the same content.
type Result struct {
	Hash      [32]byte
	Size      int64
	Score     float64
	Copies    int
	Sources   int // friends with a copy
	Locations []Location
}

// FoundFolder is a folder found by its name: one friend's, as folders with
// the same name may differ.
type FoundFolder struct {
	Peer      identity.PeerID
	ShareID   int64
	ShareName string
	Path      string // the folder within the share, "" for the whole share
	Name      string
	Files     int64 // in it and below, whatever the filters
	Bytes     int64
	Score     float64
}

// Results is the outcome of Search.
type Results struct {
	Results      []Result
	TotalGroups  int
	TotalFiles   int
	Folders      []FoundFolder // best first
	TotalFolders int
	Elapsed      time.Duration
}

// Search runs a query over every friend's list.
func (s *Service) Search(q Query) (Results, error) {
	start := time.Now()
	var online []identity.PeerID
	if q.OnlineOnly {
		online = s.opts.Peers.Online()
	}
	// Only each friend's owner in use: a snapshot being staged under the
	// spare one isn't complete.
	s.mu.Lock()
	allowed := make([]bool, len(s.ownerIDs))
	for i, p := range s.ownerIDs {
		allowed[i] = s.owners[p] == uint32(i) &&
			(len(q.Friends) == 0 || slices.Contains(q.Friends, p)) &&
			(!q.OnlineOnly || slices.Contains(online, p))
	}
	// The index has the folders in shares, but not the shares' own names.
	var shares []search.Folder
	var shareNames []string
	for _, l := range s.lists {
		if !allowed[l.owner] {
			continue
		}
		for id, sh := range l.shares {
			if sh.dirs[""].nfiles > 0 {
				shares = append(shares, search.Folder{Owner: l.owner, Share: uint32(id)})
				shareNames = append(shareNames, sh.name)
			}
		}
	}
	s.mu.Unlock()
	q.Allow = func(o uint32) bool { return int(o) < len(allowed) && allowed[o] }
	res, err := s.ix.Search(q.Query)
	if err != nil {
		return Results{}, err
	}
	scores, err := search.MatchNames(q.Text, shareNames)
	if err != nil {
		return Results{}, err
	}
	filtered := len(q.Kinds) > 0 || q.MinSize > 0 || q.MaxSize > 0
	folders := res.Folders
	for i, score := range scores {
		f := shares[i]
		if filtered && !s.ix.ShareHas(q.Query, f.Owner, f.Share) {
			continue
		}
		f.Score = score
		folders = append(folders, f)
		res.TotalFolders++
	}
	out := Results{TotalGroups: res.TotalGroups, TotalFiles: res.TotalDocs, Results: make([]Result, len(res.Groups)),
		Folders: make([]FoundFolder, 0, len(folders)), TotalFolders: res.TotalFolders}
	s.mu.Lock()
	for _, f := range folders {
		peer := s.ownerIDs[f.Owner]
		l := s.lists[peer]
		if l == nil {
			continue
		}
		// The list may have changed since.
		sh := l.shares[int64(f.Share)]
		if sh == nil || sh.dirs[f.Dir] == nil {
			continue
		}
		d := sh.dirs[f.Dir]
		found := FoundFolder{Peer: peer, ShareID: sh.id, ShareName: sh.name, Path: f.Dir, Name: sh.name,
			Files: d.nfiles, Bytes: d.nbytes, Score: f.Score}
		if f.Dir != "" {
			found.Name = f.Name()
		}
		out.Folders = append(out.Folders, found)
	}
	for i, g := range res.Groups {
		r := Result{Hash: g.Hash, Size: g.Size, Score: g.Score, Copies: g.Copies, Sources: g.Owners}
		for _, d := range g.Docs {
			loc := Location{ShareID: int64(d.Share), Dir: d.Dir, Name: d.Name, Mtime: d.Mtime}
			if int(d.Owner) < len(s.ownerIDs) {
				loc.Peer = s.ownerIDs[d.Owner]
				if l := s.lists[loc.Peer]; l != nil {
					if sh := l.shares[loc.ShareID]; sh != nil {
						loc.ShareName = sh.name
					}
				}
			}
			r.Locations = append(r.Locations, loc)
		}
		out.Results[i] = r
	}
	s.mu.Unlock()
	slices.SortFunc(out.Folders, func(a, b FoundFolder) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), compareNames(a.Name, b.Name), compareNames(a.Path, b.Path),
			bytes.Compare(a.Peer[:], b.Peer[:]), cmp.Compare(a.ShareID, b.ShareID))
	})
	limit := q.Limit
	if limit <= 0 {
		limit = search.DefaultLimit
	}
	out.Folders = out.Folders[:min(len(out.Folders), limit)]
	out.Elapsed = time.Since(start)
	return out, nil
}

// TreeFile is a file found by Tree.
type TreeFile struct {
	RelDir string // folder below the starting one, '/'-separated ("" in it)
	File
}

// ErrTooMany is returned when a folder holds more files than asked for.
var ErrTooMany = errors.New("too many files")

// Tree lists every file in a folder of a friend's share and below (path ""
// for the whole share), up to limit files. It also returns the share's
// name.
func (s *Service) Tree(p identity.PeerID, shareID int64, path string, limit int) ([]TreeFile, string, error) {
	path = strings.Trim(path, "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.lists[p]
	if l == nil {
		return nil, "", ErrNotFound
	}
	sh, ok := l.shares[shareID]
	if !ok {
		return nil, "", ErrNotFound
	}
	if _, ok := sh.dirs[path]; !ok {
		return nil, "", ErrNotFound
	}
	var out []TreeFile
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		d := sh.dirs[dir]
		for _, name := range d.fileNames() {
			doc, ok := s.ix.Doc(d.files[name])
			if !ok {
				continue
			}
			if len(out) >= limit {
				return ErrTooMany
			}
			out = append(out, TreeFile{RelDir: rel, File: File{Name: name, Size: doc.Size, Mtime: doc.Mtime,
				Hash: doc.Hash}})
		}
		for _, name := range d.dirNames() {
			sub, subRel := name, name
			if dir != "" {
				sub = dir + "/" + name
			}
			if rel != "" {
				subRel = rel + "/" + name
			}
			if err := walk(sub, subRel); err != nil {
				return err
			}
		}
		return nil
	}
	err := walk(path, "")
	return out, sh.name, err
}
