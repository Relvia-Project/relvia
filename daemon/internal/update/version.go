// SPDX-License-Identifier: GPL-3.0-or-later

package update

import (
	"cmp"
	"strconv"
	"strings"
)

// Version is a release version, MAJOR.MINOR.PATCH.
type Version [3]int

// maxPart bounds each part, so a hostile manifest can't make the numbers
// overflow or the text huge.
const maxPart = 1_000_000

// ParseVersion parses a plain MAJOR.MINOR.PATCH version: decimal parts
// without signs or leading zeros. Anything else (a "-dev" or "-rc1" suffix,
// a leading "v") is not a release version.
func ParseVersion(s string) (Version, bool) {
	var v Version
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		if p == "" || len(p) > 7 || (len(p) > 1 && p[0] == '0') {
			return v, false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return v, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n > maxPart {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// IsRelease reports whether s is a release version. Other builds (local
// builds, "0.0.0-dev") never report an update.
func IsRelease(s string) bool {
	_, ok := ParseVersion(s)
	return ok
}

// Compare returns -1, 0 or +1 as a is older than, the same as, or newer
// than b.
func (a Version) Compare(b Version) int {
	for i := range a {
		if c := cmp.Compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return 0
}

// Newer reports whether latest is a newer release than current. It is
// false if either isn't a release version.
func Newer(latest, current string) bool {
	l, ok1 := ParseVersion(latest)
	c, ok2 := ParseVersion(current)
	return ok1 && ok2 && l.Compare(c) > 0
}
