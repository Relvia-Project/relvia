// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// browseAll gets a whole folder listing, page by page.
func browseAll(g globals, p api.BrowseParams) (api.BrowseListing, error) {
	return listingAll(g, "browse.list", p.OnlyCopies, func(offset int) any {
		p.Offset = offset
		return p
	})
}

// ownSharesAll gets a whole folder listing of our own shares (shares.browse).
func ownSharesAll(g globals, p api.ShareBrowseParams) (api.BrowseListing, error) {
	return listingAll(g, "shares.browse", p.OnlyCopies, func(offset int) any {
		p.Offset = offset
		return p
	})
}

// listingAll gets every page. With onlyCopies, it waits for the daemon to
// find them.
func listingAll(g globals, method string, onlyCopies bool, params func(offset int) any) (api.BrowseListing, error) {
	if onlyCopies {
		g.timeout = max(g.timeout, 10*time.Minute)
	}
	c, ctx, cancel, st, err := connectStatus(g)
	if err != nil {
		return api.BrowseListing{}, err
	}
	defer cancel()
	defer c.Close()
	// An older daemon would ignore the parameter and list everything.
	if onlyCopies {
		if err := needFeature(st, "onlyCopies"); err != nil {
			return api.BrowseListing{}, err
		}
	}
	var all api.BrowseListing
	for {
		var l api.BrowseListing
		err := c.Call(ctx, method, params(len(all.Folders)+len(all.Files)), &l)
		if rpc := (*control.Error)(nil); errors.As(err, &rpc) && rpc.Code == control.CodeNotReady {
			continue // the call waited; ctx ends it
		}
		if err != nil {
			return api.BrowseListing{}, err
		}
		folders, files := append(all.Folders, l.Folders...), append(all.Files, l.Files...)
		all, all.Folders, all.Files = l, folders, files
		if len(l.Folders)+len(l.Files) == 0 || len(all.Folders)+len(all.Files) >= l.Total {
			return all, nil
		}
	}
}

// downloadsAll gets every download, page by page, starting over if the
// list changes in between.
func downloadsAll(g globals) (api.DownloadList, error) {
	c, ctx, cancel, err := connect(g)
	if err != nil {
		return api.DownloadList{}, err
	}
	defer cancel()
	defer c.Close()
	for range 5 {
		var all api.DownloadList
		for {
			var l api.DownloadList
			if err := c.Call(ctx, "downloads.list", api.DownloadListParams{Offset: len(all.Downloads)}, &l); err != nil {
				return api.DownloadList{}, err
			}
			if len(all.Downloads) > 0 && l.Revision != all.Revision {
				break // changed: start over
			}
			l.Downloads = append(all.Downloads, l.Downloads...)
			all = l
			if len(all.Downloads) >= all.Total {
				return all, nil
			}
		}
	}
	return api.DownloadList{}, errors.New("the download list keeps changing; try again")
}
