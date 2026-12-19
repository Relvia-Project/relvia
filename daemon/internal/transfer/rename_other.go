// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix && !linux

package transfer

// renameNoReplace moves from to to unless to exists (then an error
// matching fs.ErrExist). A file the user creates meanwhile is never
// replaced.
func renameNoReplace(from, to string) error { return linkRename(from, to) }
