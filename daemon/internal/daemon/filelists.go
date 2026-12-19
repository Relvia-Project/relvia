// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/slop/daemon/internal/api"
	"git.drakia.xyz/Relvia/slop/daemon/internal/control"
	"git.drakia.xyz/Relvia/slop/daemon/internal/filelist"
	"git.drakia.xyz/Relvia/slop/daemon/internal/identity"
	"git.drakia.xyz/Relvia/slop/daemon/internal/search"
	"git.drakia.xyz/Relvia/slop/daemon/internal/store"
)

const (
	defaultSearchLimit = 200
	maxSearchLimit     = 1000
	// Copies listed per search result (the count covers them all).
	searchCopies = 50
)

// registerFileLists serves browse.list and search.query.
func registerFileLists(srv *control.Server, fr *friends, fl *filelist.Service, dl *downloads) {
	srv.Register("browse.list", func(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.BrowseParams
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
		id, err := resolve(req.Friend, fr.friendIDs())
		if err != nil {
			return nil, err
		}
		offset, limit, err := page(req.Offset, req.Limit)
		if err != nil {
			return nil, err
		}
		l, err := fl.Browse(id, req.ShareID, req.Path)
		if errors.Is(err, filelist.ErrNotFound) {
			return nil, &control.Error{Code: control.CodeNotFound, Message: "no such folder in their shares"}
		}
		if err != nil {
			return nil, err
		}
		// The page: folders first, then files.
		total := len(l.Folders) + len(l.Files)
		start := min(offset, total)
		end := start + min(limit, total-start)
		nf := len(l.Folders)
		l.Folders, l.Files = l.Folders[min(start, nf):min(end, nf)], l.Files[max(start, nf)-nf:max(end, nf)-nf]
		st, _ := fr.pm.Friend(id)
		out := api.BrowseListing{
			Friend: id.String(), ShareID: l.ShareID, ShareName: l.ShareName, Path: l.Path,
			Online:  st.State == "online",
			Folders: make([]api.BrowseFolder, len(l.Folders)),
			Files:   make([]api.BrowseFile, len(l.Files)),
			Total:   total,
		}
		for i, f := range l.Folders {
			out.Folders[i] = api.BrowseFolder{ShareID: f.ShareID, Name: f.Name, Files: f.Files, Bytes: f.Bytes,
				HasFolders: f.HasFolders}
		}
		keys := make([]store.ContentKey, len(l.Files))
		for i, f := range l.Files {
			out.Files[i] = api.BrowseFile{Name: f.Name, Size: f.Size, ModTime: time.Unix(f.Mtime, 0).UTC(),
				Hash: hex.EncodeToString(f.Hash[:]), Kind: search.KindOf(f.Name).String()}
			keys[i] = store.ContentKey{Hash: f.Hash, Size: f.Size}
		}
		have, err := fr.db.LocalCopies(ctx, keys)
		if err != nil {
			return nil, err
		}
		busy := dl.unfinished(keys)
		for i, k := range keys {
			out.Files[i].Have = localCopy(have, k)
			out.Files[i].Downloading = busy[k]
		}
		return out, nil
	})

	srv.Register("search.query", func(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.SearchParams
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
		q := filelist.Query{
			Query: search.Query{Text: req.Text, MinSize: req.MinSize, MaxSize: req.MaxSize,
				Limit: req.Limit, MaxCopies: searchCopies},
			OnlineOnly: req.OnlineOnly,
		}
		if q.Limit <= 0 {
			q.Limit = defaultSearchLimit
		}
		q.Limit = min(q.Limit, maxSearchLimit)
		for _, k := range req.Kinds {
			kind, ok := search.ParseKind(strings.ToLower(k))
			if !ok {
				return nil, control.InvalidParams("unknown kind %q (video, audio, image, archive, document, other)", k)
			}
			q.Kinds = append(q.Kinds, kind)
		}
		known := fr.friendIDs()
		for _, f := range req.Friends {
			id, err := resolve(f, known)
			if err != nil {
				return nil, err
			}
			q.Friends = append(q.Friends, id)
		}
		res, err := fl.Search(q)
		if err != nil {
			return nil, err
		}
		online := fr.pm.Online()
		out := api.SearchResults{Results: make([]api.SearchResult, len(res.Results)), Total: res.TotalGroups,
			TotalFiles: res.TotalFiles, ElapsedMs: float64(res.Elapsed.Microseconds()) / 1000}
		for i, r := range res.Results {
			sr := api.SearchResult{Hash: hex.EncodeToString(r.Hash[:]), Size: r.Size, Score: r.Score,
				Sources: r.Sources, Copies: r.Copies, Locations: make([]api.SearchLocation, len(r.Locations))}
			var seen []identity.PeerID
			for j, loc := range r.Locations {
				on := slices.Contains(online, loc.Peer)
				sr.Locations[j] = api.SearchLocation{Friend: loc.Peer.String(), ShareID: loc.ShareID,
					ShareName: loc.ShareName, Path: loc.Dir, Name: loc.Name,
					ModTime: time.Unix(loc.Mtime, 0).UTC(), Online: on}
				if on && !slices.Contains(seen, loc.Peer) {
					seen = append(seen, loc.Peer)
					sr.Online++
				}
			}
			if len(r.Locations) > 0 {
				sr.Name = r.Locations[0].Name
				sr.Kind = search.KindOf(sr.Name).String()
			}
			out.Results[i] = sr
		}
		keys := make([]store.ContentKey, len(res.Results))
		for i, r := range res.Results {
			keys[i] = store.ContentKey{Hash: r.Hash, Size: r.Size}
		}
		have, err := fr.db.LocalCopies(ctx, keys)
		if err != nil {
			return nil, err
		}
		busy := dl.unfinished(keys)
		for i, k := range keys {
			out.Results[i].Have = localCopy(have, k)
			out.Results[i].Downloading = busy[k]
		}
		return out, nil
	})
}

func localCopy(have map[store.ContentKey]store.LocalCopy, k store.ContentKey) *api.LocalCopy {
	c, ok := have[k]
	if !ok {
		return nil
	}
	return &api.LocalCopy{ShareID: c.ShareID, ShareName: c.ShareName, Path: c.RelPath}
}
