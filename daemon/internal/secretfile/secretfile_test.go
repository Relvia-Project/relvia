// SPDX-License-Identifier: GPL-3.0-or-later

package secretfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestWrite: Write creates and replaces the file, leaves no temporary file
// behind, and (on Unix) makes it owner-only.
func TestWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	for _, data := range []string{"first", "second"} {
		if err := Write(path, []byte(data)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != data {
			t.Fatalf("read back %q, %v; want %q", got, err, data)
		}
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temporary file left behind: %v", err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v, want 0600", fi.Mode().Perm())
		}
	}
}
