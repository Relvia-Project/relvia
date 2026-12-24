// SPDX-License-Identifier: GPL-3.0-or-later

package search

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/blevesearch/vellum"
)

// Doc is one file in a friend's list.
type Doc struct {
	Owner uint32 // caller-assigned source (a friend)
	Share uint32 // the owner's share ID
	Dir   string // '/'-separated folder within the share, "" at its root
	Name  string
	Size  int64
	Mtime int64
	Hash  [32]byte
}

// DocID identifies a document in an Index. IDs of removed documents are
// reused, but only after the index is compacted.
type DocID uint32

// maxAtoms bounds how much of a very long name is indexed.
const maxAtoms = 512

// tokSeq is a tokenized name: atom term IDs in order, plus the words made of
// several atoms (their own terms, so "s01e02" matches as a whole).
type tokSeq struct {
	atoms []uint32
	words []wordSpan
	ends  []uint16 // where each word ends (atom index), for every word
	digit uint64   // bit i: word i has a digit (first 64 words)
}

type wordSpan struct {
	term       uint32
	start, end uint16 // atom range [start, end)
}

type dirEntry struct {
	key   string // dirKey(owner, share, dir)
	owner uint32
	share uint32
	dir   string
	segs  []tokSeq // the name of each folder in the path
	// docs may hold removed documents until the next compaction.
	docs []DocID
	live int
}

type docEntry struct {
	Doc
	dir     uint32
	content uint32 // interned (Hash, Size), for grouping
	name    tokSeq
	kind    Kind
	live    bool
}

type contentKey struct {
	hash [32]byte
	size int64
}

// Index is an in-memory inverted index of file names and their folders.
// It is safe for concurrent use; searches run in parallel with each other.
type Index struct {
	mu       sync.RWMutex
	terms    map[string]uint32
	termText []string  // append-only
	post     [][]DocID // term -> documents whose name has it
	dpost    [][]uint32
	docs     []docEntry
	free     []DocID
	live     int
	removed  []DocID // removed but still in postings until compaction
	dirs     []dirEntry
	dirIDs   map[string]uint32
	freeDirs []uint32
	contents map[contentKey]uint32
	refs     []uint32 // documents per content ID
	freeCont []uint32

	fst      *vellum.FST
	fstTerms int // terms covered by fst
}

// New returns an empty index.
func New() *Index {
	return &Index{terms: map[string]uint32{}, dirIDs: map[string]uint32{}, contents: map[contentKey]uint32{}}
}

// Len is the number of documents.
func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.live
}

func (ix *Index) termID(s string) uint32 {
	if id, ok := ix.terms[s]; ok {
		return id
	}
	id := uint32(len(ix.termText))
	ix.terms[s] = id
	ix.termText = append(ix.termText, s)
	ix.post = append(ix.post, nil)
	ix.dpost = append(ix.dpost, nil)
	return id
}

func (ix *Index) tokenize(text string) tokSeq {
	var seq tokSeq
	for _, w := range Tokenize(text) {
		if len(seq.atoms)+len(w.Atoms) > maxAtoms {
			break
		}
		start := len(seq.atoms)
		for _, a := range w.Atoms {
			seq.atoms = append(seq.atoms, ix.termID(a))
		}
		if len(w.Atoms) > 1 {
			seq.words = append(seq.words, wordSpan{term: ix.termID(w.Text), start: uint16(start), end: uint16(len(seq.atoms))})
		}
		if n := len(seq.ends); n < 64 && hasDigit(w.Text) {
			seq.digit |= 1 << n
		}
		seq.ends = append(seq.ends, uint16(len(seq.atoms)))
	}
	return seq
}

// uniqueTerms lists each term of a sequence once.
func (t tokSeq) uniqueTerms() []uint32 {
	out := make([]uint32, 0, len(t.atoms)+len(t.words))
	out = append(out, t.atoms...)
	for _, w := range t.words {
		out = append(out, w.term)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func dirKey(owner, share uint32, dir string) string {
	return strconv.FormatUint(uint64(owner), 10) + "/" + strconv.FormatUint(uint64(share), 10) + "/" + dir
}

func (ix *Index) internDir(owner, share uint32, dir string) uint32 {
	key := dirKey(owner, share, dir)
	if id, ok := ix.dirIDs[key]; ok {
		return id
	}
	e := dirEntry{key: key, owner: owner, share: share, dir: key[len(key)-len(dir):]}
	var terms []uint32
	if dir != "" {
		for name := range strings.SplitSeq(dir, "/") {
			seq := ix.tokenize(name)
			e.segs = append(e.segs, seq)
			terms = append(terms, seq.uniqueTerms()...)
		}
		slices.Sort(terms)
		terms = slices.Compact(terms)
	}
	var id uint32
	if n := len(ix.freeDirs); n > 0 {
		id = ix.freeDirs[n-1]
		ix.freeDirs = ix.freeDirs[:n-1]
		ix.dirs[id] = e
	} else {
		id = uint32(len(ix.dirs))
		ix.dirs = append(ix.dirs, e)
	}
	ix.dirIDs[key] = id
	for _, t := range terms {
		ix.dpost[t] = append(ix.dpost[t], id)
	}
	return id
}

func (ix *Index) internContent(d Doc) uint32 {
	k := contentKey{d.Hash, d.Size}
	id, ok := ix.contents[k]
	if !ok {
		if n := len(ix.freeCont); n > 0 {
			id = ix.freeCont[n-1]
			ix.freeCont = ix.freeCont[:n-1]
		} else {
			id = uint32(len(ix.refs))
			ix.refs = append(ix.refs, 0)
		}
		ix.contents[k] = id
	}
	ix.refs[id]++
	return id
}

// Add indexes a document and returns its ID.
func (ix *Index) Add(d Doc) DocID {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.addLocked(d)
}

// AddBatch indexes several documents under one lock.
func (ix *Index) AddBatch(docs []Doc) []DocID {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ids := make([]DocID, len(docs))
	for i, d := range docs {
		ids[i] = ix.addLocked(d)
	}
	return ids
}

func (ix *Index) addLocked(d Doc) DocID {
	dir := ix.internDir(d.Owner, d.Share, d.Dir)
	e := docEntry{Doc: d, dir: dir, content: ix.internContent(d), name: ix.tokenize(d.Name), kind: KindOf(d.Name), live: true}
	var id DocID
	if n := len(ix.free); n > 0 {
		id = ix.free[n-1]
		ix.free = ix.free[:n-1]
		ix.docs[id] = e
	} else {
		id = DocID(len(ix.docs))
		ix.docs = append(ix.docs, e)
	}
	for _, t := range e.name.uniqueTerms() {
		ix.post[t] = append(ix.post[t], id)
	}
	de := &ix.dirs[dir]
	de.docs = append(de.docs, id)
	de.live++
	ix.live++
	return id
}

// Remove deletes documents. Their IDs stay reserved until compaction.
func (ix *Index) Remove(ids ...DocID) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, id := range ids {
		if int(id) >= len(ix.docs) || !ix.docs[id].live {
			continue
		}
		e := &ix.docs[id]
		e.live = false
		ix.dirs[e.dir].live--
		// Removed documents never reach grouping, so the content ID can be
		// reused at once.
		if ix.refs[e.content]--; ix.refs[e.content] == 0 {
			delete(ix.contents, contentKey{e.Hash, e.Size})
			ix.freeCont = append(ix.freeCont, e.content)
		}
		ix.live--
		ix.removed = append(ix.removed, id)
	}
	if len(ix.removed) > 4096 && len(ix.removed) > ix.live/2 {
		ix.compactLocked()
	}
}

// Doc returns a document (ok is false if it was removed).
func (ix *Index) Doc(id DocID) (Doc, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if int(id) >= len(ix.docs) || !ix.docs[id].live {
		return Doc{}, false
	}
	return ix.docs[id].Doc, true
}

// compactLocked drops removed documents and empty folders from every list
// and frees their IDs.
func (ix *Index) compactLocked() {
	for t, p := range ix.post {
		ix.post[t] = slices.DeleteFunc(p, func(id DocID) bool { return !ix.docs[id].live })
	}
	for _, id := range ix.removed {
		ix.docs[id] = docEntry{}
	}
	ix.free = append(ix.free, ix.removed...)
	ix.removed = ix.removed[:0]
	emptyDir := func(d uint32) bool { return ix.dirs[d].live == 0 }
	for t, p := range ix.dpost {
		ix.dpost[t] = slices.DeleteFunc(p, emptyDir)
	}
	for i := range ix.dirs {
		d := &ix.dirs[i]
		if d.key == "" {
			continue
		}
		if d.live == 0 {
			delete(ix.dirIDs, d.key)
			*d = dirEntry{}
			ix.freeDirs = append(ix.freeDirs, uint32(i))
			continue
		}
		di := uint32(i)
		d.docs = slices.DeleteFunc(d.docs, func(id DocID) bool {
			e := &ix.docs[id]
			return !e.live || e.dir != di
		})
	}
}

// Compact drops removed documents now instead of when enough accumulate.
func (ix *Index) Compact() {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.compactLocked()
}

// Commit makes terms added since the last commit available to prefix and
// typo-tolerant matching (exact matches work at once). Call it after a
// batch of changes.
func (ix *Index) Commit() error {
	ix.mu.RLock()
	n := len(ix.termText)
	have := ix.fstTerms
	// termText is append-only, so this prefix never changes.
	terms := ix.termText[:n]
	ix.mu.RUnlock()
	if n == have {
		return nil
	}
	order := make([]uint32, n)
	for i := range order {
		order[i] = uint32(i)
	}
	slices.SortFunc(order, func(a, b uint32) int { return strings.Compare(terms[a], terms[b]) })
	var buf bytes.Buffer
	b, err := vellum.New(&buf, nil)
	if err != nil {
		return err
	}
	for _, id := range order {
		if err := b.Insert([]byte(terms[id]), uint64(id)); err != nil {
			return err
		}
	}
	if err := b.Close(); err != nil {
		return err
	}
	fst, err := vellum.Load(buf.Bytes())
	if err != nil {
		return err
	}
	ix.mu.Lock()
	if n > ix.fstTerms {
		ix.fst, ix.fstTerms = fst, n
	}
	ix.mu.Unlock()
	return nil
}
