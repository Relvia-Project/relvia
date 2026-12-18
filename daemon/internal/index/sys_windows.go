// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
)

// fileID is not cheaply available from a directory walk on Windows; size and
// mtime are enough to detect changes there.
func fileID(fs.FileInfo) string { return "" }

// systemHidden reports the Hidden or System attribute.
func systemHidden(info fs.FileInfo) bool {
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes&(syscall.FILE_ATTRIBUTE_HIDDEN|syscall.FILE_ATTRIBUTE_SYSTEM) != 0
	}
	return false
}

// volumeKey identifies the volume a path lives on ("C:" or a UNC share).
func volumeKey(path string, _ fs.FileInfo) string {
	return strings.ToUpper(filepath.VolumeName(path))
}
