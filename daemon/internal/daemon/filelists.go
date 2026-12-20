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

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/filelist"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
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
		l, err := fl.Browse(id, req.ShareID, req.Path, offset, limit)
		if errors.Is(err, filelist.ErrNotFound) {
			return nil, &control.Error{Code: control.CodeNotFound, Message: "no such folder in their shares"}
		}
		if err != nil {
			return nil, err
		}
		st, _ := fr.pm.Friend(id)
		out := browseListing(l, id.String())
		out.Online = st.State == "online"
		keys := make([]store.ContentKey, len(l.Files))
		for i, f := range l.Files {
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

	srv.Register("shares.browse", func(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.ShareBrowseParams
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
		var viewer *identity.PeerID
		if req.AsFriend != "" {
			id, err := resolve(req.AsFriend, fr.friendIDs())
			if err != nil {
				return nil, err
			}
			viewer = &id
		}
		offset, limit, err := page(req.Offset, req.Limit)
		if err != nil {
			return nil, err
		}
		l, err := fl.BrowseOwn(ctx, viewer, req.ShareID, req.Path, offset, limit)
		if errors.Is(err, filelist.ErrNotFound) {
			return nil, &control.Error{Code: control.CodeNotFound, Message: "no such folder in the shares"}
		}
		if err != nil {
			return nil, err
		}
		friend := ""
		if viewer != nil {
			friend = viewer.String()
		}
		return browseListing(l, friend), nil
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

// browseListing converts a listing for browse.list and shares.browse.
func browseListing(l filelist.Listing, friend string) api.BrowseListing {
	out := api.BrowseListing{
		Friend: friend, ShareID: l.ShareID, ShareName: l.ShareName, Path: l.Path,
		Folders: make([]api.BrowseFolder, len(l.Folders)),
		Files:   make([]api.BrowseFile, len(l.Files)),
		Total:   l.Total,
	}
	for i, f := range l.Folders {
		out.Folders[i] = api.BrowseFolder{ShareID: f.ShareID, Name: f.Name, Files: f.Files, Bytes: f.Bytes,
			HasFolders: f.HasFolders}
	}
	for i, f := range l.Files {
		out.Files[i] = api.BrowseFile{Name: f.Name, Size: f.Size, ModTime: time.Unix(f.Mtime, 0).UTC(),
			Hash: hex.EncodeToString(f.Hash[:]), Kind: search.KindOf(f.Name).String()}
	}
	return out
}
