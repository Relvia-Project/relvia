// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/windows"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// fsRoots lists the drive letters. GetLogicalDrives doesn't touch the
// drives, so empty optical drives or offline network drives don't block.
func fsRoots() []api.FSRoot {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return []api.FSRoot{{Path: `C:\`, Name: `C:`}}
	}
	var roots []api.FSRoot
	for i := range 26 {
		if mask&(1<<i) != 0 {
			letter := string(rune('A'+i)) + ":"
			roots = append(roots, api.FSRoot{Path: letter + `\`, Name: letter})
		}
	}
	return roots
}

func isHiddenAttr(info fs.FileInfo) bool {
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
	}
	return false
}
