// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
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

// registerFileLists serves browse.list, shares.browse, stats.onlyCopies and
// search.query.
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
		var l filelist.Listing
		if req.OnlyCopies {
			l, err = fl.BrowseOnly(ctx, id, req.ShareID, req.Path, offset, limit)
		} else {
			l, err = fl.Browse(id, req.ShareID, req.Path, offset, limit)
		}
		if errors.Is(err, filelist.ErrNotFound) {
			return nil, &control.Error{Code: control.CodeNotFound, Message: "no such folder in their shares"}
		}
		if err != nil {
			return nil, notReady(err)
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
		l, err := fl.BrowseOwn(ctx, viewer, req.ShareID, req.Path, req.OnlyCopies, offset, limit)
		if errors.Is(err, filelist.ErrNotFound) {
			return nil, &control.Error{Code: control.CodeNotFound, Message: "no such folder in the shares"}
		}
		if err != nil {
			return nil, notReady(err)
		}
		friend := ""
		if viewer != nil {
			friend = viewer.String()
		}
		return browseListing(l, friend), nil
	})

	srv.Register("stats.onlyCopies", func(ctx context.Context, _ *control.Session, _ json.RawMessage) (any, error) {
		files, bytes, err := fl.OwnOnlyTotals(ctx)
		if err != nil {
			return nil, notReady(err)
		}
		return api.OnlyCopies{Files: files, Bytes: bytes}, nil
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
		var err error
		if q.Kinds, err = parseKinds(req.Kinds); err != nil {
			return nil, err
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
			TotalFiles: res.TotalFiles, ElapsedMs: float64(res.Elapsed.Microseconds()) / 1000,
			Folders: make([]api.SearchFolder, len(res.Folders)), TotalFolders: res.TotalFolders}
		for i, f := range res.Folders {
			out.Folders[i] = api.SearchFolder{Friend: f.Peer.String(), Online: slices.Contains(online, f.Peer),
				ShareID: f.ShareID, ShareName: f.ShareName, Path: f.Path, Name: f.Name, Files: f.Files,
				Bytes: f.Bytes, Score: f.Score}
		}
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

// notReady tells clients to ask again if err is that a calculation isn't
// done yet.
func notReady(err error) error {
	if errors.Is(err, filelist.ErrNotReady) {
		return &control.Error{Code: control.CodeNotReady, Message: "still looking for files with only one copy; try again"}
	}
	return err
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
