// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
	"git.drakia.xyz/Relvia/slop/daemon/internal/search"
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

// Listing is the content of one folder of a friend's share.
type Listing struct {
	ShareID   int64 // 0 at the top, which lists the shares as folders
	ShareName string
	Path      string
	Folders   []Folder
	Files     []File
}

// Browse lists a folder of a friend's share; shareID 0 lists their shares.
// Names are sorted case-insensitively.
func (s *Service) Browse(p identity.PeerID, shareID int64, path string) (Listing, error) {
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
		sortFolders(out.Folders)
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
	for name := range d.subdirs {
		sub := name
		if path != "" {
			sub = path + "/" + name
		}
		if n := sh.dirs[sub]; n != nil {
			out.Folders = append(out.Folders, Folder{ShareID: shareID, Name: name, Files: n.nfiles, Bytes: n.nbytes,
				HasFolders: len(n.subdirs) > 0})
		}
	}
	sortFolders(out.Folders)
	for name, id := range d.files {
		if doc, ok := s.ix.Doc(id); ok {
			out.Files = append(out.Files, File{Name: name, Size: doc.Size, Mtime: doc.Mtime, Hash: doc.Hash})
		}
	}
	slices.SortFunc(out.Files, func(a, b File) int { return compareNames(a.Name, b.Name) })
	return out, nil
}

func compareNames(a, b string) int {
	if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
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

// Results is the outcome of Search.
type Results struct {
	Results     []Result
	TotalGroups int
	TotalFiles  int
	Elapsed     time.Duration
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
	s.mu.Unlock()
	q.Allow = func(o uint32) bool { return int(o) < len(allowed) && allowed[o] }
	res, err := s.ix.Search(q.Query)
	if err != nil {
		return Results{}, err
	}
	out := Results{TotalGroups: res.TotalGroups, TotalFiles: res.TotalDocs, Results: make([]Result, len(res.Groups))}
	s.mu.Lock()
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
		names := make([]string, 0, len(d.files))
		for name := range d.files {
			names = append(names, name)
		}
		slices.SortFunc(names, compareNames)
		for _, name := range names {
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
		subs := make([]string, 0, len(d.subdirs))
		for name := range d.subdirs {
			subs = append(subs, name)
		}
		slices.SortFunc(subs, compareNames)
		for _, name := range subs {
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
