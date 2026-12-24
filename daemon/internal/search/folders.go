// SPDX-License-Identifier: GPL-3.0-or-later

package search

import (
	"cmp"
	"slices"
	"strings"
)

// Folder is a folder found by its name.
type Folder struct {
	Owner uint32
	Share uint32
	Dir   string // '/'-separated path within the share, never ""
	Score float64
}

// Name is the folder's own name.
func (f Folder) Name() string {
	return f.Dir[strings.LastIndexByte(f.Dir, '/')+1:]
}

// passes reports whether a document gets through the query's filters.
func (q *Query) passes(e *docEntry, kinds uint32) bool {
	return e.live && (kinds == 0 || kinds&(1<<e.kind) != 0) && e.Size >= q.MinSize &&
		(q.MaxSize <= 0 || e.Size <= q.MaxSize) && (q.Allow == nil || q.Allow(e.Owner))
}

func (q *Query) kindMask() uint32 {
	var kinds uint32
	for _, k := range q.Kinds {
		kinds |= 1 << k
	}
	return kinds
}

// folders finds the folders with every query word in their path and at
// least one in their own name: "pink floyd" finds "Pink Floyd" but not each
// album in it, and "pink floyd wall" finds "Pink Floyd/The Wall". Only
// folders with a file that passes the filters count, in them or below. It
// returns the best q.Limit, and how many there are.
func (ix *Index) folders(qws []qword, q *Query, kinds uint32) ([]Folder, int) {
	// The index only knows the folders with files directly in them. The
	// path of each contains its parents', so these are candidates for the
	// parents too.
	best, bestN := 0, -1
	for i := range qws {
		n := 0
		ix.eachDir(&qws[i], func(uint32) { n++ })
		if bestN < 0 || n < bestN {
			best, bestN = i, n
		}
	}
	tried := make(map[uint32]struct{})
	found := make(map[string]struct{}) // dirEntry keys
	var out []Folder
	above := make([]wmatch, len(qws)) // best match in the parents
	own := make([]wmatch, len(qws))
	ms := make([]wmatch, len(qws))
	ix.eachDir(&qws[best], func(id uint32) {
		if _, ok := tried[id]; ok {
			return
		}
		tried[id] = struct{}{}
		d := &ix.dirs[id]
		if d.live == 0 || (q.Allow != nil && !q.Allow(d.owner)) {
			return
		}
		clear(above)
		checked := false
		end := -1 // of the folder's path within d.dir
		for i := range d.segs {
			if n := strings.IndexByte(d.dir[end+1:], '/'); n >= 0 {
				end += 1 + n
			} else {
				end = len(d.dir)
			}
			all, inName := true, false
			for w := range qws {
				own[w] = matchSeq(&qws[w], &d.segs[i])
				own[w].inName = own[w].q != qNone
				ms[w] = own[w]
				if own[w].inName {
					inName = true
				} else if ms[w] = above[w]; ms[w].q == qNone {
					all = false
				}
			}
			for w, m := range own {
				if m.q > above[w].q {
					above[w] = wmatch{q: m.q}
				}
			}
			if !all || !inName {
				continue
			}
			key := d.key[:len(d.key)-len(d.dir)+end]
			if _, ok := found[key]; ok {
				continue
			}
			if !checked {
				if !slices.ContainsFunc(d.docs, func(id DocID) bool { return q.passes(&ix.docs[id], kinds) }) {
					return
				}
				checked = true
			}
			found[key] = struct{}{}
			out = append(out, Folder{Owner: d.owner, Share: d.share, Dir: d.dir[:end], Score: score(ms, &d.segs[i])})
		}
	})
	slices.SortFunc(out, func(a, b Folder) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), strings.Compare(a.Name(), b.Name()),
			strings.Compare(a.Dir, b.Dir), cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.Share, b.Share))
	})
	return slices.Clip(out[:min(len(out), q.Limit)]), len(out)
}

// eachDir reports every folder whose path may match the word, some of them
// more than once.
func (ix *Index) eachDir(qw *qword, fn func(id uint32)) {
	emit := func(terms *termSet) {
		terms.each(func(t uint32) {
			for _, d := range ix.dpost[t] {
				fn(d)
			}
		})
	}
	emit(&qw.terms)
	if len(qw.seq) > 0 {
		// Unlike rarestAtom, which also counts files, any atom will do.
		emit(&qw.seq[0])
	}
}

// ShareHas reports whether a share has a file that passes the query's
// filters. The text isn't used.
func (ix *Index) ShareHas(q Query, owner, share uint32) bool {
	kinds := q.kindMask()
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	for i := range ix.docs {
		if e := &ix.docs[i]; e.Owner == owner && e.Share == share && q.passes(e, kinds) {
			return true
		}
	}
	return false
}

// MatchNames scores a few names against a query text, as Search does file
// names. The result has the positions in names of those that match.
func MatchNames(text string, names []string) (map[int]float64, error) {
	if len(names) == 0 {
		return nil, nil
	}
	ix := New()
	docs := make([]Doc, len(names))
	for i, n := range names {
		docs[i] = Doc{Name: n, Size: int64(i)} // sizes keep them apart
	}
	ix.AddBatch(docs)
	if err := ix.Commit(); err != nil {
		return nil, err
	}
	res, err := ix.Search(Query{Text: text, Limit: len(names)})
	if err != nil {
		return nil, err
	}
	out := make(map[int]float64, len(res.Groups))
	for _, g := range res.Groups {
		out[int(g.Size)] = g.Score
	}
	return out, nil
}
