// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// freeSpace returns the bytes available to us on the volume holding dir.
func freeSpace(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return 0, err
	}
	return int64(avail), nil
}

// makeSparse marks a part file sparse, so extending it to its full size
// doesn't write zeros over the whole range first.
func makeSparse(f *os.File) {
	rc, err := f.SyscallConn()
	if err != nil {
		return
	}
	rc.Control(func(fd uintptr) {
		var n uint32
		windows.DeviceIoControl(windows.Handle(fd), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil)
	})
}

// openShared opens a file for reading without stopping its owner from
// renaming or deleting it meanwhile (os.Open doesn't allow deletes).
func openShared(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(fixLongPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// fixLongPath adds the \\?\ prefix to long absolute paths, as the os
// package does for its own calls.
func fixLongPath(p string) string {
	if len(p) < 248 || strings.HasPrefix(p, `\\?\`) || !filepath.IsAbs(p) {
		return p
	}
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + filepath.Clean(p)[2:]
	}
	return `\\?\` + filepath.Clean(p)
}

// zoneInternet is the Mark of the Web for a file from the internet zone:
// Explorer, SmartScreen and Office then warn before running or editing it,
// as for a browser download.
const zoneInternet = "[ZoneTransfer]\r\nZoneId=3\r\n"

// markDownloaded tags a finished download with the Mark of the Web, in its
// Zone.Identifier stream. Best effort: volumes without alternate data
// streams (FAT, many network shares) just don't get it.
func markDownloaded(path string) {
	os.WriteFile(fixLongPath(path)+":Zone.Identifier", []byte(zoneInternet), 0o644)
}
