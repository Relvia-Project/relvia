// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// FuzzSafeRelDir checks that folder paths from friends stay inside the
// download folder once sanitized, whatever they contain.
func FuzzSafeRelDir(f *testing.F) {
	for _, s := range []string{"Music/Album", "../../etc", "a/../../b", `C:\Windows`, "/abs/path",
		`..\..\x`, "CON/aux.txt", "a\x00b", "  . /.. ", `\\server\share`, "a//b///c"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, rel string) {
		for _, goos := range []string{"windows", "linux"} {
			out := SafeRelDir(rel, goos)
			if goos != runtime.GOOS {
				continue // filepath follows the OS this runs on
			}
			if filepath.IsAbs(out) || filepath.VolumeName(out) != "" {
				t.Fatalf("SafeRelDir(%q) = %q: absolute", rel, out)
			}
			root := filepath.Join(string(filepath.Separator), "srv", "dl")
			joined := filepath.Join(root, out)
			r, err := filepath.Rel(root, joined)
			if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
				t.Fatalf("SafeRelDir(%q) = %q escapes the folder", rel, out)
			}
			for _, part := range strings.Split(out, string(filepath.Separator)) {
				if out != "" && (part == "" || part == "." || part == "..") {
					t.Fatalf("SafeRelDir(%q) = %q has part %q", rel, out, part)
				}
			}
		}
	})
}
