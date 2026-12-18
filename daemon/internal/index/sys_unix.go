// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package index

import (
	"io/fs"
	"strconv"
	"syscall"
)

// fileID returns "dev:inode" for change detection.
func fileID(info fs.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return strconv.FormatUint(uint64(st.Dev), 10) + ":" + strconv.FormatUint(uint64(st.Ino), 10)
	}
	return ""
}

// systemHidden reports OS-level hidden/system flags (none on Unix; dotfiles
// are handled by name).
func systemHidden(fs.FileInfo) bool { return false }

// volumeKey identifies the device a path lives on, for per-volume limits.
func volumeKey(path string, info fs.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return "dev:" + strconv.FormatUint(uint64(st.Dev), 10)
	}
	return path
}
