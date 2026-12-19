// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package secretfile

import "os"

// Restrict makes path readable and writable by its owner only.
func Restrict(path string) error {
	return os.Chmod(path, 0o600)
}
