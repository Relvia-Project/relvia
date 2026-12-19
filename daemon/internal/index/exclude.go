// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"path/filepath"
	"runtime"
	"strings"
)

// What's never indexed, even inside a share (Options.OwnFiles and
// Options.Exclude): the files the daemon keeps in its data and config
// folders (identity key, database, config) and its log folder. Subfolders
// of the data folder may be shared: the system service keeps its download
// folder there. Anything indexed there before goes at the next full scan.

// resolvePath returns p cleaned, with symlinks resolved if it exists, so
// the same folder compares equal however it's reached.
func resolvePath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// foldCase: paths compare case-insensitively on Windows and macOS.
func foldCase(p string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}

func canonical(p string) string { return foldCase(resolvePath(p)) }

// SameDir reports whether a and b are the same folder, after resolving
// symlinks (case-insensitively on Windows and macOS).
func SameDir(a, b string) bool { return canonical(a) == canonical(b) }

// Within reports whether folder p is dir or inside it, after resolving
// symlinks in both (case-insensitively on Windows and macOS).
func Within(p, dir string) bool {
	_, ok := relWithin(canonical(p), canonical(dir))
	return ok
}

// relWithin returns p relative to dir ('/'-separated, "" for dir itself)
// if p is dir or inside it. Both are canonical already.
func relWithin(p, dir string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

// private is what's never indexed in one share: folders relative to its
// root (case-folded), "" for the root.
type private struct {
	dirs  []string // with everything in them
	files []string // just their own files
}

// privateIn works out what's never indexed in a share.
func (ix *Indexer) privateIn(root string) private {
	var out private
	if len(ix.exclude) == 0 && len(ix.ownFiles) == 0 {
		return out
	}
	r := canonical(root)
	for _, e := range ix.exclude {
		if _, ok := relWithin(r, e); ok {
			return private{dirs: []string{""}}
		}
		if rel, ok := relWithin(e, r); ok {
			out.dirs = append(out.dirs, rel)
		}
	}
	for _, d := range ix.ownFiles {
		if rel, ok := relWithin(d, r); ok {
			out.files = append(out.files, rel)
		}
	}
	return out
}

// excludesDir reports whether nothing in folder rel is indexed.
func (p private) excludesDir(rel string) bool {
	if len(p.dirs) == 0 {
		return false
	}
	rel = foldCase(rel)
	for _, x := range p.dirs {
		if x == "" || rel == x || strings.HasPrefix(rel, x+"/") {
			return true
		}
	}
	return false
}

// excludesFiles reports whether the files in folder rel aren't indexed.
func (p private) excludesFiles(rel string) bool {
	if p.excludesDir(rel) {
		return true
	}
	rel = foldCase(rel)
	for _, x := range p.files {
		if rel == x {
			return true
		}
	}
	return false
}
