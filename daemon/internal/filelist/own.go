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
// Order and paging are those of Browse.
func (s *Service) BrowseOwn(ctx context.Context, viewer *identity.PeerID, shareID int64, path string,
	offset, limit int) (Listing, error) {
	path = strings.Trim(path, "/")
	shares := s.opts.Shares()
	if viewer != nil {
		shares = s.visible(*viewer)
	}
	out := Listing{ShareID: shareID, Path: path, Folders: []Folder{}, Files: []File{}}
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
		sortFolders(out.Folders)
		out.Total = len(out.Folders)
		start := min(offset, out.Total)
		out.Folders = out.Folders[start : start+min(limit, out.Total-start)]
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
	prefix := ""
	if path != "" {
		prefix = raw + "/"
	}
	children := map[string]*Folder{}
	for _, d := range dirs {
		if d.Dir == raw {
			continue
		}
		name, rest, deeper := strings.Cut(strings.TrimPrefix(d.Dir, prefix), "/")
		name = listName(name)
		f := children[name]
		if f == nil {
			f = &Folder{ShareID: shareID, Name: name}
			children[name] = f
		}
		f.Files += d.Files
		f.Bytes += d.Bytes
		f.HasFolders = f.HasFolders || (deeper && rest != "")
	}
	files, err := s.opts.Store.DirFiles(ctx, shareID, raw)
	if err != nil {
		return out, err
	}
	for i := range files {
		files[i].Name = listName(files[i].Name)
	}
	slices.SortFunc(files, func(a, b store.ListFile) int { return compareNames(a.Name, b.Name) })
	names := sortedNames(children)

	out.Total = len(names) + len(files)
	start := min(offset, out.Total)
	end := start + min(limit, out.Total-start)
	nd := len(names)
	for _, name := range names[min(start, nd):min(end, nd)] {
		out.Folders = append(out.Folders, *children[name])
	}
	for _, f := range files[max(start, nd)-nd : max(end, nd)-nd] {
		lf := File{Name: f.Name, Size: f.Size, Mtime: f.Mtime}
		copy(lf.Hash[:], f.RootHash)
		out.Files = append(out.Files, lf)
	}
	return out, nil
}
