// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import "testing"

func TestListName(t *testing.T) {
	for _, c := range []struct{ raw, listed string }{
		{"caf\xe9.txt", "caf%E9.txt"},
		{"\xff", "%FF"},
		{"M\xfcsik/名前/caf\xe9 50%.mp3", "M%FCsik/名前/caf%E9 50%.mp3"},
		{"a\xed\xa0\x80b", "a%ED%A0%80b"}, // an unpaired surrogate on Windows
	} {
		if got := listName(c.raw); got != c.listed || !validDir(got) {
			t.Errorf("listName(%q) = %q, want %q", c.raw, got, c.listed)
		}
		if raw, ok := unlistName(c.listed); !ok || raw != c.raw {
			t.Errorf("unlistName(%q) = %q, %v", c.listed, raw, ok)
		}
	}
	// Valid names stay as they are, and aren't taken for escaped ones.
	for _, n := range []string{"", "a.txt", "café", "\uFFFD", "100%", "a%20b", "caf%C3%A9", "%e9", "%E"} {
		if got := listName(n); got != n {
			t.Errorf("listName(%q) = %q", n, got)
		}
		if raw, ok := unlistName(n); ok {
			t.Errorf("unlistName(%q) = %q", n, raw)
		}
	}
}
