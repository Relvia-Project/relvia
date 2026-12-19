// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// maxListing caps fs.listDirectory so a huge directory can't produce an
// enormous reply.
const maxListing = 20000

// fs.* lets a (possibly remote) GUI browse the daemon's filesystem to pick
// folders. It is read-only and returns metadata only, never file contents;
// only authorized sessions can call it.
func registerFS(srv *control.Server) {
	srv.Register("fs.roots", func(context.Context, *control.Session, json.RawMessage) (any, error) {
		return fsRoots(), nil
	})
	srv.Register("fs.listDirectory", func(_ context.Context, _ *control.Session, p json.RawMessage) (any, error) {
		var req api.FSListParams
		if err := control.DecodeParams(p, &req); err != nil {
			return nil, err
		}
		return listDirectory(req)
	})
}

func listDirectory(req api.FSListParams) (api.FSListing, error) {
	if req.Path == "" || !filepath.IsAbs(req.Path) {
		return api.FSListing{}, control.InvalidParams("path must be absolute")
	}
	dir := filepath.Clean(req.Path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return api.FSListing{}, control.InvalidParams("no such directory: %s", dir)
		case errors.Is(err, fs.ErrPermission):
			return api.FSListing{}, control.InvalidParams("permission denied: %s", dir)
		}
		return api.FSListing{}, err
	}

	out := api.FSListing{Path: dir, Entries: []api.FSEntry{}}
	if parent := filepath.Dir(dir); parent != dir {
		out.Parent = parent
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue // vanished or unreadable
		}
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			if target, err := os.Stat(filepath.Join(dir, e.Name())); err == nil {
				isDir = target.IsDir()
			}
		}
		if req.DirsOnly && !isDir {
			continue
		}
		if len(out.Entries) == maxListing {
			out.Truncated = true
			break
		}
		fe := api.FSEntry{
			Name:    e.Name(),
			IsDir:   isDir,
			ModTime: info.ModTime().UTC(),
			Hidden:  strings.HasPrefix(e.Name(), ".") || isHiddenAttr(info),
		}
		if !isDir {
			fe.Size = info.Size()
		}
		out.Entries = append(out.Entries, fe)
	}
	slices.SortFunc(out.Entries, func(a, b api.FSEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}
