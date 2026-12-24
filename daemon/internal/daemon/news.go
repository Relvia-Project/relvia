// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/filelist"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/search"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

const (
	defaultNewsLimit = 100
	maxNewsLimit     = 1000
	// newsHaveMax is how many files an entry may have for news.list to
	// count which of them we have.
	newsHaveMax = 200
)

// parseKinds reads the names of file kinds in a request.
func parseKinds(names []string) ([]search.Kind, error) {
	var out []search.Kind
	for _, k := range names {
		kind, ok := search.ParseKind(strings.ToLower(k))
		if !ok {
			return nil, control.InvalidParams("unknown kind %q (video, audio, image, archive, document, other)", k)
		}
		out = append(out, kind)
	}
	return out, nil
}

func newsFilter(f api.NewsFilter, fr *friends) (filelist.NewsFilter, error) {
	out := filelist.NewsFilter{MinSize: f.MinSize, MaxSize: f.MaxSize, OnlineOnly: f.OnlineOnly}
	var err error
	if out.Kinds, err = parseKinds(f.Kinds); err != nil {
		return out, err
	}
	known := fr.friendIDs()
	for _, name := range f.Friends {
		id, err := resolve(name, known)
		if err != nil {
			return out, err
		}
		out.Friends = append(out.Friends, id)
	}
	return out, nil
}

// registerNews serves news.list and news.files.
func registerNews(srv *control.Server, fr *friends, fl *filelist.Service, dl *downloads) {
	// newsFiles converts an entry's files, noting those we have or are
	// downloading.
	newsFiles := func(ctx context.Context, files []filelist.TreeFile) ([]api.NewsFile, error) {
		keys := make([]store.ContentKey, len(files))
		for i, f := range files {
			keys[i] = store.ContentKey{Hash: f.Hash, Size: f.Size}
		}
		have, err := fr.db.LocalCopies(ctx, keys)
		if err != nil {
			return nil, err
		}
		busy := dl.unfinished(keys)
		out := make([]api.NewsFile, len(files))
		for i, f := range files {
			out[i] = api.NewsFile{Path: f.RelDir, BrowseFile: api.BrowseFile{Name: f.Name, Size: f.Size,
				ModTime: time.Unix(f.Mtime, 0).UTC(), Hash: hex.EncodeToString(f.Hash[:]),
				Kind: search.KindOf(f.Name).String(), Have: localCopy(have, keys[i]), Downloading: busy[keys[i]]}}
		}
		return out, nil
	}

	srv.Register("news.list", func(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.NewsListParams
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
		q, err := newsFilter(req.NewsFilter, fr)
		if err != nil {
			return nil, err
		}
		limit := req.Limit
		if limit <= 0 {
			limit = defaultNewsLimit
		}
		entries, err := fl.News(ctx, q, min(limit, maxNewsLimit))
		if err != nil {
			return nil, err
		}
		online := fr.pm.Online()
		out := api.NewsList{Entries: make([]api.NewsEntry, len(entries))}
		for i, e := range entries {
			ne := api.NewsEntry{Friend: e.Peer.String(), Online: slices.Contains(online, e.Peer), ShareID: e.ShareID,
				ShareName: e.ShareName, Path: e.Dir, Whole: e.Below, From: e.From, To: e.To,
				SeenAt: time.Unix(e.Seen, 0).UTC(), Files: e.Files, Bytes: e.Bytes, Filtered: e.Filtered}
			if e.Files <= newsHaveMax {
				files, _, err := fl.NewsFiles(ctx, e, q, 0, newsHaveMax)
				if err != nil {
					return nil, err
				}
				list, err := newsFiles(ctx, files)
				if err != nil {
					return nil, err
				}
				n := int64(0)
				for _, f := range list {
					if f.Have != nil {
						n++
					}
				}
				ne.Have = &n
				if len(list) == 1 {
					ne.File = &list[0]
				}
			}
			out.Entries[i] = ne
		}
		return out, nil
	})

	srv.Register("news.files", func(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.NewsFilesParams
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
		id, err := resolve(req.Friend, fr.friendIDs())
		if err != nil {
			return nil, err
		}
		q, err := newsFilter(req.NewsFilter, fr)
		if err != nil {
			return nil, err
		}
		offset, limit, err := page(req.Offset, req.Limit)
		if err != nil {
			return nil, err
		}
		files, total, err := fl.NewsFiles(ctx, filelist.NewsEntry{Peer: id, ShareID: req.ShareID,
			Dir: strings.Trim(req.Path, "/"), Below: req.Whole, From: req.From, To: req.To}, q, offset, limit)
		if err != nil {
			return nil, err
		}
		list, err := newsFiles(ctx, files)
		if err != nil {
			return nil, err
		}
		return api.NewsFiles{Files: list, Total: total}, nil
	})
}
