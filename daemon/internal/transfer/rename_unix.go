// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package transfer

import (
	"errors"
	"os"
	"syscall"
)

// linkRename moves from to to unless to exists (then an error matching
// fs.ErrExist): a hard link fails on an existing name, where rename would
// replace it. Filesystems without hard links fall back to a plain rename.
func linkRename(from, to string) error {
	err := os.Link(from, to)
	switch {
	case err == nil:
		return os.Remove(from)
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP),
		errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EMLINK):
		// No hard links here (FAT, some network shares).
		if _, serr := os.Lstat(to); serr == nil {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EEXIST}
		}
		return os.Rename(from, to)
	default:
		return err
	}
}
