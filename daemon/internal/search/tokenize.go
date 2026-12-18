// SPDX-License-Identifier: GPL-3.0-or-later

// Package search is the fuzzy filename index over friends' file lists:
// normalization and tokenizing, an inverted index with an FST term
// dictionary for prefix and typo-tolerant lookups, ranking, grouping of
// identical files and result filters.
package search

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Fold normalizes text for matching: Unicode NFKC, case folding and no
// diacritics, so "Ångström" and "ANGSTROM" compare equal.
func Fold(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return strings.ToLower(s)
	}
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFKC, cases.Fold())
	out, _, err := transform.String(t, s)
	if err != nil {
		return strings.ToLower(s)
	}
	return out
}

// Word is one run of letters and digits in a name, folded. Atoms are its
// finer parts, split at letter/digit and camelCase boundaries ("S01E02" is
// the word "s01e02" with atoms s, 01, e, 02); a word that doesn't split has
// a single atom equal to the word.
type Word struct {
	Text  string
	Atoms []string
}

type runeClass uint8

const (
	classSep runeClass = iota
	classUpper
	classLower // also letters without case
	classDigit
	classSkip // apostrophes: "Don't" is one word, "dont"
)

func classify(r rune) runeClass {
	switch {
	case r == '\'' || r == '’':
		return classSkip
	case unicode.IsDigit(r):
		return classDigit
	case unicode.IsUpper(r) || unicode.IsTitle(r):
		return classUpper
	case unicode.IsLetter(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r):
		return classLower
	}
	return classSep
}

// Tokenize splits a name into words. Everything but letters and digits
// separates words (". _ - [ ] ( )" and spaces alike).
func Tokenize(name string) []Word {
	var words []Word
	var atoms []string
	var cur []rune
	var curClass, prevClass runeClass
	flushAtom := func() {
		if len(cur) > 0 {
			atoms = append(atoms, Fold(string(cur)))
			cur = cur[:0]
		}
	}
	flushWord := func() {
		flushAtom()
		if len(atoms) == 0 {
			return
		}
		w := Word{Text: strings.Join(atoms, ""), Atoms: atoms}
		if len(atoms) == 1 {
			w.Atoms = []string{w.Text}
		}
		words = append(words, w)
		atoms = nil
	}
	rs := []rune(name)
	for i, r := range rs {
		c := classify(r)
		switch c {
		case classSkip:
			continue
		case classSep:
			flushWord()
			prevClass = classSep
			continue
		}
		if len(cur) > 0 {
			split := false
			switch {
			case (c == classDigit) != (curClass == classDigit):
				split = true // letter <-> digit
			case c == classUpper && prevClass == classLower:
				split = true // camelCase
			case c == classUpper && prevClass == classUpper && i+1 < len(rs) && classify(rs[i+1]) == classLower && len(cur) > 1:
				// "XMLParser": the P starts a new atom. A single capital
				// before it ("Xml") does not.
				split = true
			}
			if split {
				flushAtom()
			}
		}
		if len(cur) == 0 {
			curClass = c
			if c == classUpper {
				curClass = classLower
			}
		}
		cur = append(cur, r)
		prevClass = c
	}
	flushWord()
	return words
}
