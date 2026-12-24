// SPDX-License-Identifier: GPL-3.0-or-later

package search

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/blevesearch/vellum"
	"github.com/blevesearch/vellum/levenshtein"
)

// Query is a search request.
type Query struct {
	Text    string
	Kinds   []Kind // empty: every kind
	MinSize int64
	MaxSize int64 // 0: no limit
	// Allow filters by owner (friend); nil allows all.
	Allow func(owner uint32) bool
	// Limit caps the groups returned, and the folders (default 200).
	Limit int
	// MaxCopies caps the copies listed per group (default 50); Owners and
	// Copies still count them all.
	MaxCopies int
}

// Group is one result: every matching copy of the same content.
type Group struct {
	Hash   [32]byte
	Size   int64
	Score  float64
	Docs   []Doc // the best-ranked copy first
	Copies int   // matching copies, including any not listed in Docs
	Owners int   // distinct owners with a matching copy
}

// Results is the outcome of a search.
type Results struct {
	Groups      []Group
	TotalGroups int // before Limit
	TotalDocs   int // matching documents
	// Folders are the folders found by name, best first.
	Folders      []Folder
	TotalFolders int // before Limit
}

const (
	// DefaultLimit is Query.Limit when it isn't set.
	DefaultLimit     = 200
	defaultMaxCopies = 50
)

// quality of a token match, best last.
type quality uint8

const (
	qNone quality = iota
	qTypo
	qPrefix
	qExact
)

var qualityScore = [...]float64{qNone: 0, qTypo: 4, qPrefix: 7, qExact: 10}

// Weights and bonuses (see the package tests for the behaviour they give).
const (
	dirWeight     = 0.5 // a word matched only in the folder path
	inOrderBonus  = 2
	adjacentBonus = 3
	leadingBonus  = 1 // the first query word starts the name
	// Per word of the name no query word matched; words with digits
	// (years, "1080p", "x264") are usually release details, not title.
	extraWordCost  = 0.4
	extraDigitCost = 0.15
	maxExtraCost   = 4
	fuzzyMinRunes1 = 5 // edit distance 1 from this length
	fuzzyMinRunes2 = 9 // edit distance 2 from this length
)

var (
	levOnce sync.Once
	lev     [3]*levenshtein.LevenshteinAutomatonBuilder
	levErr  error
)

func levBuilder(d uint8) (*levenshtein.LevenshteinAutomatonBuilder, error) {
	levOnce.Do(func() {
		for _, k := range []uint8{1, 2} {
			if lev[k], levErr = levenshtein.NewLevenshteinAutomatonBuilder(k, false); levErr != nil {
				return
			}
		}
	})
	return lev[d], levErr
}

// termSet maps terms to match quality. Most sets are tiny (an exact term
// and a few prefix or typo terms), where a slice beats a map.
type termSet struct {
	small []termQ
	big   map[uint32]quality
}

type termQ struct {
	term uint32
	q    quality
}

const smallSet = 16

func (s *termSet) get(t uint32) quality {
	if s.big != nil {
		return s.big[t]
	}
	for _, e := range s.small {
		if e.term == t {
			return e.q
		}
	}
	return qNone
}

func (s *termSet) set(t uint32, q quality) {
	if s.big != nil {
		if s.big[t] < q {
			s.big[t] = q
		}
		return
	}
	for i := range s.small {
		if s.small[i].term == t {
			s.small[i].q = max(s.small[i].q, q)
			return
		}
	}
	if len(s.small) < smallSet {
		s.small = append(s.small, termQ{t, q})
		return
	}
	s.big = make(map[uint32]quality, 2*smallSet)
	for _, e := range s.small {
		s.big[e.term] = e.q
	}
	s.small = nil
	s.big[t] = q
}

func (s *termSet) each(fn func(t uint32)) {
	if s.big != nil {
		for t := range s.big {
			fn(t)
		}
		return
	}
	for _, e := range s.small {
		fn(e.term)
	}
}

// qword is a query word and the terms it matches.
type qword struct {
	text  string
	terms termSet // terms matching the whole word
	// seq has, for a word of several atoms, the terms each atom matches
	// (exact; the last atom also by prefix). The atoms must appear in a row.
	seq []termSet
}

// wmatch is where a query word matched in a document.
type wmatch struct {
	q          quality
	inName     bool
	start, end int // atom positions (in the name; of no use for the path)
}

// Search runs a query. An empty query (no letters or digits) finds nothing.
func (ix *Index) Search(q Query) (Results, error) {
	words := Tokenize(q.Text)
	if len(words) == 0 {
		return Results{}, nil
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	if q.MaxCopies <= 0 {
		q.MaxCopies = defaultMaxCopies
	}
	kinds := q.kindMask()

	ix.mu.RLock()
	defer ix.mu.RUnlock()

	qws := make([]qword, len(words))
	for i, w := range words {
		qw, err := ix.expand(w)
		if err != nil {
			return Results{}, err
		}
		qws[i] = qw
	}

	// Candidates come from the most selective word; the others are checked
	// per document.
	best, bestEst := 0, -1
	for i := range qws {
		if est := ix.estimate(&qws[i]); bestEst < 0 || est < bestEst {
			best, bestEst = i, est
		}
	}
	seen := make([]uint64, (len(ix.docs)+63)/64)
	var cands []DocID
	add := func(id DocID) {
		w, bit := id/64, uint64(1)<<(id%64)
		if seen[w]&bit == 0 {
			seen[w] |= bit
			cands = append(cands, id)
		}
	}
	ix.candidates(&qws[best], add)

	var hits []hit
	matches := make([]wmatch, len(qws))
	for _, id := range cands {
		e := &ix.docs[id]
		if !q.passes(e, kinds) {
			continue
		}
		ok := true
		for i := range qws {
			if matches[i] = ix.match(&qws[i], e); matches[i].q == qNone {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, hit{id, score(matches, &e.name)})
		}
	}

	res := ix.group(hits, q)
	res.Folders, res.TotalFolders = ix.folders(qws, &q, kinds)
	return res, nil
}

type hit struct {
	id    DocID
	score float64
}

// acc accumulates one group while grouping.
type acc struct {
	best   hit
	copies int
	owners int
	owner0 uint32   // first owner seen
	more   []uint32 // further distinct owners (rarely needed)
	slot   int      // position in the results, or -1
}

func (a *acc) addOwner(o uint32) {
	if a.owners == 0 {
		a.owner0, a.owners = o, 1
		return
	}
	if o == a.owner0 || slices.Contains(a.more, o) {
		return
	}
	a.more = append(a.more, o)
	a.owners++
}

// better orders groups: higher score, then more owners, then name.
func (ix *Index) better(a, b *acc) bool {
	if a.best.score != b.best.score {
		return a.best.score > b.best.score
	}
	if a.owners != b.owners {
		return a.owners > b.owners
	}
	if c := strings.Compare(ix.docs[a.best.id].Name, ix.docs[b.best.id].Name); c != 0 {
		return c < 0
	}
	return a.best.id < b.best.id
}

// group merges hits with identical content (hash and size) and returns the
// best Limit groups, each listing its copies best first.
func (ix *Index) group(hits []hit, q Query) Results {
	// index maps content ID to group number + 1.
	index := make([]int32, len(ix.refs))
	accs := make([]acc, 0, len(hits))
	for _, h := range hits {
		e := &ix.docs[h.id]
		gi := index[e.content] - 1
		if gi < 0 {
			gi = int32(len(accs))
			index[e.content] = gi + 1
			accs = append(accs, acc{best: h, slot: -1})
		}
		a := &accs[gi]
		a.copies++
		a.addOwner(e.Owner)
		if h.score > a.best.score || (h.score == a.best.score && h.id < a.best.id) {
			a.best = h
		}
	}

	// Keep the best Limit groups in a min-heap (worst on top).
	top := make([]int32, 0, min(q.Limit, len(accs)))
	worse := func(i, j int) bool { return ix.better(&accs[top[j]], &accs[top[i]]) }
	down := func(i int) {
		for {
			l := 2*i + 1
			if l >= len(top) {
				return
			}
			m := l
			if r := l + 1; r < len(top) && worse(r, l) {
				m = r
			}
			if !worse(m, i) {
				return
			}
			top[i], top[m] = top[m], top[i]
			i = m
		}
	}
	up := func(i int) {
		for i > 0 {
			p := (i - 1) / 2
			if !worse(i, p) {
				return
			}
			top[i], top[p] = top[p], top[i]
			i = p
		}
	}
	for gi := range accs {
		if len(top) < q.Limit {
			top = append(top, int32(gi))
			up(len(top) - 1)
		} else if ix.better(&accs[gi], &accs[top[0]]) {
			top[0] = int32(gi)
			down(0)
		}
	}
	slices.SortFunc(top, func(a, b int32) int {
		if ix.better(&accs[a], &accs[b]) {
			return -1
		}
		return 1
	})

	out := make([]Group, len(top))
	for slot, gi := range top {
		a := &accs[gi]
		a.slot = slot
		e := &ix.docs[a.best.id]
		out[slot] = Group{Hash: e.Hash, Size: e.Size, Score: a.best.score, Copies: a.copies, Owners: a.owners}
	}
	// Copies of the returned groups, best first.
	copies := make([][]hit, len(top))
	for _, h := range hits {
		e := &ix.docs[h.id]
		if slot := accs[index[e.content]-1].slot; slot >= 0 {
			copies[slot] = append(copies[slot], h)
		}
	}
	for slot, hs := range copies {
		slices.SortFunc(hs, func(a, b hit) int {
			if c := cmp.Compare(b.score, a.score); c != 0 {
				return c
			}
			return cmp.Compare(a.id, b.id)
		})
		if len(hs) > q.MaxCopies {
			hs = hs[:q.MaxCopies]
		}
		docs := make([]Doc, len(hs))
		for i, h := range hs {
			docs[i] = ix.docs[h.id].Doc
		}
		out[slot].Docs = docs
	}
	return Results{Groups: out, TotalGroups: len(accs), TotalDocs: len(hits)}
}

func hasDigit(s string) bool {
	return strings.IndexFunc(s, unicode.IsDigit) >= 0
}

// expand finds the terms a query word matches: exactly, by prefix (words
// of two or more characters), and within the allowed edit distance (words
// without digits: a different number isn't a typo).
func (ix *Index) expand(w Word) (qword, error) {
	qw := qword{text: w.Text}
	if err := ix.lookup(w.Text, true, !hasDigit(w.Text), &qw.terms); err != nil {
		return qw, err
	}
	if len(w.Atoms) > 1 {
		qw.seq = make([]termSet, len(w.Atoms))
		for i, a := range w.Atoms {
			if err := ix.lookup(a, i == len(w.Atoms)-1, false, &qw.seq[i]); err != nil {
				return qw, err
			}
		}
	}
	return qw, nil
}

func (ix *Index) lookup(text string, prefix, fuzzy bool, out *termSet) error {
	set := out.set
	if id, ok := ix.terms[text]; ok {
		set(id, qExact)
	}
	if ix.fst == nil {
		return nil
	}
	runes := utf8.RuneCountInString(text)
	if prefix && (runes >= 2 || hasDigit(text)) {
		it, err := ix.fst.Iterator([]byte(text), prefixEnd(text))
		for err == nil {
			_, v := it.Current()
			set(uint32(v), qPrefix)
			err = it.Next()
		}
		if !errors.Is(err, vellum.ErrIteratorDone) {
			return err
		}
	}
	if fuzzy && runes >= fuzzyMinRunes1 {
		d := uint8(1)
		if runes >= fuzzyMinRunes2 {
			d = 2
		}
		lb, err := levBuilder(d)
		if err != nil {
			return err
		}
		dfa, err := lb.BuildDfa(text, d)
		if err != nil {
			return err
		}
		it, err := ix.fst.Search(dfa, nil, nil)
		for err == nil {
			_, v := it.Current()
			set(uint32(v), qTypo)
			err = it.Next()
		}
		if !errors.Is(err, vellum.ErrIteratorDone) {
			return err
		}
	}
	return nil
}

// prefixEnd is the smallest key greater than every key starting with p
// (nil if there is none).
func prefixEnd(p string) []byte {
	b := []byte(p)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return b[:i+1]
		}
	}
	return nil
}

func (ix *Index) termCost(terms *termSet) int {
	n := 0
	terms.each(func(t uint32) {
		n += len(ix.post[t])
		for _, d := range ix.dpost[t] {
			n += len(ix.dirs[d].docs)
		}
	})
	return n
}

// estimate is roughly how many candidates a word produces.
func (ix *Index) estimate(qw *qword) int {
	n := ix.termCost(&qw.terms)
	if len(qw.seq) > 0 {
		n += ix.termCost(&qw.seq[ix.rarestAtom(qw)])
	}
	return n
}

func (ix *Index) rarestAtom(qw *qword) int {
	best, bestN := 0, -1
	for i := range qw.seq {
		if n := ix.termCost(&qw.seq[i]); bestN < 0 || n < bestN {
			best, bestN = i, n
		}
	}
	return best
}

// candidates reports every document that may match the word.
func (ix *Index) candidates(qw *qword, add func(DocID)) {
	emit := func(terms *termSet) {
		terms.each(func(t uint32) {
			for _, id := range ix.post[t] {
				add(id)
			}
			for _, d := range ix.dpost[t] {
				for _, id := range ix.dirs[d].docs {
					add(id)
				}
			}
		})
	}
	emit(&qw.terms)
	if len(qw.seq) > 0 {
		emit(&qw.seq[ix.rarestAtom(qw)])
	}
}

// match finds a query word's best match in a document's name, else in its
// folder path.
func (ix *Index) match(qw *qword, e *docEntry) wmatch {
	if m := matchSeq(qw, &e.name); m.q != qNone {
		m.inName = true
		return m
	}
	var best wmatch
	segs := ix.dirs[e.dir].segs
	for i := range segs {
		if m := matchSeq(qw, &segs[i]); m.q > best.q {
			best = m
		}
	}
	return best
}

func matchSeq(qw *qword, s *tokSeq) wmatch {
	var best wmatch
	better := func(q quality, start, end int) {
		if q > best.q {
			best = wmatch{q: q, start: start, end: end}
		}
	}
	for i, t := range s.atoms {
		if q := qw.terms.get(t); q != qNone {
			better(q, i, i+1)
		}
	}
	for _, w := range s.words {
		if q := qw.terms.get(w.term); q != qNone {
			better(q, int(w.start), int(w.end))
		}
	}
	if n := len(qw.seq); n > 0 && best.q < qExact {
		for i := 0; i+n <= len(s.atoms); i++ {
			q := qExact
			for j := range qw.seq {
				q = min(q, qw.seq[j].get(s.atoms[i+j]))
				if q == qNone {
					break
				}
			}
			better(q, i, i+n)
		}
	}
	return best
}

// score ranks a document from where each query word matched: match quality
// (exact > prefix > typo, name > folder), words in order and next to each
// other, and few extra words in the name.
func score(ms []wmatch, name *tokSeq) float64 {
	s := 0.0
	for i, m := range ms {
		w := qualityScore[m.q]
		if !m.inName {
			w *= dirWeight
		}
		s += w
		if i > 0 && m.inName && ms[i-1].inName {
			if m.start >= ms[i-1].end {
				s += inOrderBonus
			}
			if m.start == ms[i-1].end {
				s += adjacentBonus
			}
		}
	}
	if ms[0].inName && ms[0].start == 0 {
		s += leadingBonus
	}
	extra, start := 0.0, 0
	for wi, end := range name.ends {
		covered := false
		for _, m := range ms {
			if m.inName && m.start < int(end) && m.end > start {
				covered = true
				break
			}
		}
		if !covered {
			if wi < 64 && name.digit&(1<<wi) != 0 {
				extra += extraDigitCost
			} else {
				extra += extraWordCost
			}
		}
		start = int(end)
	}
	return s - min(extra, maxExtraCost)
}
