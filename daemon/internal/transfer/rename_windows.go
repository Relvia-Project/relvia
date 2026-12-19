// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"os"

	"golang.org/x/sys/windows"
)

// renameNoReplace moves from to to unless to exists (then an error
// matching fs.ErrExist). os.Rename would replace it.
func renameNoReplace(from, to string) error {
	f, err := windows.UTF16PtrFromString(fixLongPath(from))
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(fixLongPath(to))
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(f, t, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
