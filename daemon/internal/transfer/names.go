// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// maxNameUnits is the longest file name both Windows (UTF-16 units) and
// common Linux filesystems (bytes) accept.
const maxNameUnits = 255

// SafeName turns a file name a friend sent into one that is valid on goos
// ("windows" or anything else for Unix rules): invalid characters become
// '_', Windows' reserved device names get a '_' prefix, trailing dots and
// spaces are dropped on Windows, and overlong names are shortened, keeping
// the extension. It never returns "", "." or "..".
func SafeName(name, goos string) string {
	name = strings.ToValidUTF8(name, "�")
	windows := goos == "windows"
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == 0:
			r = '_'
		case windows && (r < 0x20 || strings.ContainsRune(`<>:"\|?*`, r)):
			r = '_'
		}
		b.WriteRune(r)
	}
	name = b.String()
	if windows {
		name = strings.TrimRight(name, ". ")
	}
	if name == "" || name == "." || name == ".." {
		return "_"
	}
	if windows && reservedOnWindows(name) {
		name = "_" + name
	}
	return shorten(name, windows)
}

// reservedOnWindows reports whether a name is a DOS device name (CON,
// NUL, COM1, ...), which Windows reserves with any extension too.
func reservedOnWindows(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		return stem[3] >= '0' && stem[3] <= '9'
	}
	if (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && len(stem) > 3 {
		switch stem[3:] { // superscript digits count too
		case "¹", "²", "³":
			return true
		}
	}
	return false
}

// nameLen is a name's length as the filesystem counts it.
func nameLen(s string, windows bool) int {
	if windows {
		return len(utf16.Encode([]rune(s)))
	}
	return len(s)
}

// shorten trims a name to maxNameUnits, cutting the stem at a character
// boundary and keeping a short extension.
func shorten(name string, windows bool) string {
	if nameLen(name, windows) <= maxNameUnits {
		return name
	}
	ext := filepath.Ext(name)
	if nameLen(ext, windows) > 16 {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	budget := maxNameUnits - nameLen(ext, windows)
	for nameLen(stem, windows) > budget {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	if windows {
		stem = strings.TrimRight(stem, ". ")
	}
	return stem + ext
}

// SafeRelDir sanitizes a '/'-separated relative folder path component by
// component and returns it in the local OS form ("" stays "").
func SafeRelDir(rel, goos string) string {
	var parts []string
	for p := range strings.SplitSeq(rel, "/") {
		if p == "" {
			continue
		}
		parts = append(parts, SafeName(p, goos))
	}
	return filepath.Join(parts...)
}

// numbered returns "stem (n).ext".
func numbered(name string, n int) string {
	ext := filepath.Ext(name)
	if ext == name { // ".bashrc": no stem
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	return stem + " (" + strconv.Itoa(n) + ")" + ext
}

// freePath returns dir/name, or dir/"name (n).ext" with the lowest n that
// doesn't exist yet. Existence is checked on disk, so case-insensitive
// filesystems count names differing only in case as taken.
func freePath(dir, name string, windows bool) (string, error) {
	for n := 0; n < 10000; n++ {
		cand := name
		if n > 0 {
			cand = shorten(numbered(name, n), windows)
		}
		p := filepath.Join(dir, cand)
		_, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("too many files with the same name")
}
