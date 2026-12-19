// SPDX-License-Identifier: GPL-3.0-or-later

// Package secretfile writes files only the current user may read: keys
// and identity backups.
package secretfile

import (
	"fmt"
	"os"
)

// Write replaces path with data, atomically (through path+".tmp"). The file
// is restricted (see Restrict) before data goes into it.
func Write(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := Restrict(tmp); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("restrict access to %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
