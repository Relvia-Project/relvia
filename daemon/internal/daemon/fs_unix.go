// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"io/fs"
	"os"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func fsRoots() []api.FSRoot {
	roots := []api.FSRoot{{Path: "/", Name: "/"}}
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		roots = append(roots, api.FSRoot{Path: home, Name: "Home"})
	}
	return roots
}

func isHiddenAttr(fs.FileInfo) bool { return false }
