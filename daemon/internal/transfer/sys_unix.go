// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package transfer

import (
	"os"

	"golang.org/x/sys/unix"
)

// freeSpace returns the bytes available to us on the filesystem holding
// dir.
func freeSpace(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil //nolint:unconvert // field types differ by OS
}

// makeSparse does nothing: extending a file with truncate leaves a hole on
// Unix filesystems.
func makeSparse(*os.File) {}

// openShared opens a file for reading.
func openShared(path string) (*os.File, error) { return os.Open(path) }

// markDownloaded tags a finished download as coming from elsewhere; only
// Windows has a convention for that (see sys_windows.go).
func markDownloaded(string) {}
