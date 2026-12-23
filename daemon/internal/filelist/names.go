// SPDX-License-Identifier: GPL-3.0-or-later

package filelist

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// File systems allow names that aren't valid UTF-8 (any bytes on Linux,
// such as old Latin-1 names; unpaired surrogates on Windows), but the
// peer protocol and the control API don't. Such names are listed with each
// invalid byte escaped as %XX. That's only what friends see: they ask for
// content by hash, never by path.

// listName returns a file name or a '/'-separated path as it appears in
// our list. The same name always gives the same result, so a removal finds
// the file it was listed as.
func listName(p string) string {
	if utf8.ValidString(p) {
		return p
	}
	var b strings.Builder
	for i := 0; i < len(p); {
		r, n := utf8.DecodeRuneInString(p[i:])
		if r == utf8.RuneError && n == 1 {
			fmt.Fprintf(&b, "%%%02X", p[i])
		} else {
			b.WriteString(p[i : i+n])
		}
		i += n
	}
	return b.String()
}

// unlistName returns the path that listName escaped as p, and whether p
// can be such a path.
func unlistName(p string) (string, bool) {
	hex := func(c byte) int { return strings.IndexByte("0123456789ABCDEF", c) }
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		// Invalid bytes are never ASCII, so the first digit is 8 to F.
		if p[i] == '%' && i+2 < len(p) && hex(p[i+1]) >= 8 && hex(p[i+2]) >= 0 {
			b.WriteByte(byte(hex(p[i+1])<<4 | hex(p[i+2])))
			i += 2
			continue
		}
		b.WriteByte(p[i])
	}
	raw := b.String()
	return raw, raw != p && listName(raw) == p
}
