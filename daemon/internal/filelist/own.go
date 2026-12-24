// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"context"
	"slices"
	"strings"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// BrowseOwn lists a folder of our own shares, from the index our list is
// made of, so it shows what friends get. With a viewer, only the shares
// that friend can see; without, all of them. shareID 0 lists the shares.
// Order and paging are those of Browse, and so is only: just the files no
// friend shares a copy of with us, whoever the viewer is.
func (s *Service) BrowseOwn(ctx context.Context, viewer *identity.PeerID, shareID int64, path string,
	only bool, offset, limit int) (Listing, error) {
	path = strings.Trim(path, "/")
	shares := s.opts.Shares()
	if viewer != nil {
		shares = s.visible(*viewer)
	}
	out := Listing{ShareID: shareID, Path: path, Folders: []Folder{}, Files: []File{}}
	var onlyDirs map[int64][]store.DirTotals
	if only {
		var err error
		if onlyDirs, err = s.ownOnlyDirs(ctx); err != nil {
			return out, err
		}
	}
	if shareID == 0 && only {
		for _, sh := range shares {
			out.addOnlyShare(sh.ID, sh.Name, onlyDirs[sh.ID])
		}
		out.pageShares(offset, limit)
		return out, nil
	}
	if shareID == 0 {
		totals, err := s.opts.Store.ShareTotals(ctx)
		if err != nil {
			return out, err
		}
		for _, sh := range shares {
			sub, err := s.opts.Store.HasSubfolders(ctx, sh.ID, "")
			if err != nil {
				return out, err
			}
			t := totals[sh.ID]
			out.Folders = append(out.Folders, Folder{ShareID: sh.ID, Name: sh.Name, Files: t.Files,
				Bytes: t.Bytes, HasFolders: sub})
		}
		out.pageShares(offset, limit)
		return out, nil
	}
	i := slices.IndexFunc(shares, func(sh store.Share) bool { return sh.ID == shareID })
	if i < 0 {
		return out, ErrNotFound
	}
	out.ShareName = shares[i].Name

	dirs, err := s.opts.Store.DirTotalsUnder(ctx, shareID, path)
	if err != nil {
		return out, err
	}
	// raw is the folder's path on disk: a listed path can be an escaped one.
	raw := path
	if path != "" && len(dirs) == 0 {
		if p, ok := unlistName(path); ok {
			raw = p
			if dirs, err = s.opts.Store.DirTotalsUnder(ctx, shareID, raw); err != nil {
				return out, err
			}
		}
	}
	// A folder exists if files are in it or below it; the share root
	// always does.
	if path != "" && len(dirs) == 0 {
		return out, ErrNotFound
	}
	files, err := s.ownFiles(ctx, shareID, raw, only)
	if err != nil {
		return out, err
	}
	for i := range files {
		files[i].Name = listName(files[i].Name)
	}
	if only {
		dirs = onlyDirs[shareID]
	}
	out.fill(dirs, raw, files, offset, limit)
	return out, nil
}

func (s *Service) ownFiles(ctx context.Context, shareID int64, dir string, only bool) ([]store.ListFile, error) {
	if only {
		return s.opts.Store.OwnOnlyFiles(ctx, shareID, dir)
	}
	return s.opts.Store.DirFiles(ctx, shareID, dir)
}

// pageShares sorts a list of shares and keeps the page asked for.
func (l *Listing) pageShares(offset, limit int) {
	sortFolders(l.Folders)
	l.Total = len(l.Folders)
	start := min(offset, l.Total)
	l.Folders = l.Folders[start : start+min(limit, l.Total-start)]
}

// fill makes a page of the listing of a folder, from the totals of the
// folders of its share (those outside it are skipped) and the files directly
// in it.
func (l *Listing) fill(dirs []store.DirTotals, dir string, files []store.ListFile, offset, limit int) {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	children := map[string]*Folder{}
	for _, d := range dirs {
		if d.Dir == dir || !strings.HasPrefix(d.Dir, prefix) {
			continue
		}
		name, rest, deeper := strings.Cut(strings.TrimPrefix(d.Dir, prefix), "/")
		name = listName(name)
		f := children[name]
		if f == nil {
			f = &Folder{ShareID: l.ShareID, Name: name}
			children[name] = f
		}
		f.Files += d.Files
		f.Bytes += d.Bytes
		f.HasFolders = f.HasFolders || (deeper && rest != "")
	}
	slices.SortFunc(files, func(a, b store.ListFile) int { return compareNames(a.Name, b.Name) })
	names := sortedNames(children)

	l.Total = len(names) + len(files)
	start := min(offset, l.Total)
	end := start + min(limit, l.Total-start)
	nd := len(names)
	for _, name := range names[min(start, nd):min(end, nd)] {
		l.Folders = append(l.Folders, *children[name])
	}
	for _, f := range files[max(start, nd)-nd : max(end, nd)-nd] {
		lf := File{Name: f.Name, Size: f.Size, Mtime: f.Mtime}
		copy(lf.Hash[:], f.RootHash)
		l.Files = append(l.Files, lf)
	}
}
