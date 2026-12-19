// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// browseAll gets a whole folder listing, page by page.
func browseAll(g globals, p api.BrowseParams) (api.BrowseListing, error) {
	c, ctx, cancel, err := connect(g)
	if err != nil {
		return api.BrowseListing{}, err
	}
	defer cancel()
	defer c.Close()
	var all api.BrowseListing
	for {
		p.Offset = len(all.Folders) + len(all.Files)
		var l api.BrowseListing
		if err := c.Call(ctx, "browse.list", p, &l); err != nil {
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
