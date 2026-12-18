// SPDX-License-Identifier: GPL-3.0-or-later

package search

import (
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFold(t *testing.T) {
	for in, want := range map[string]string{
		"The Avengers": "the avengers",
		"Ångström":     "angstrom",
		"Amélie":       "amelie",
		"ＡＢＣ１２３":       "abc123", // fullwidth (NFKC)
		"Straße":       "strasse",
		"ﬁle":          "file", // ligature (NFKC)
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func words(ws []Word) string {
	var parts []string
	for _, w := range ws {
		if len(w.Atoms) > 1 {
			parts = append(parts, w.Text+"("+strings.Join(w.Atoms, ",")+")")
		} else {
			parts = append(parts, w.Text)
		}
	}
	return strings.Join(parts, " ")
}

func TestTokenize(t *testing.T) {
	for in, want := range map[string]string{
		"The.Avengers.2012.1080p.mkv":   "the avengers 2012 1080p(1080,p) mkv",
		"Show_S01E02-[Group](x264)":     "show s01e02(s,01,e,02) group x264(x,264)",
		"MyDocument.docx":               "mydocument(my,document) docx",
		"XMLParser":                     "xmlparser(xml,parser)",
		"Don't Stop Me Now.flac":        "dont stop me now flac",
		"Amélie (2001).mkv":             "amelie 2001 mkv",
		"  ..  ":                        "",
		"track01":                       "track01(track,01)",
		"日本語 ファイル.txt":                  "日本語 ファイル txt",
		"Music/Artist - Album/01 Intro": "music artist album 01 intro",
	} {
		if got := words(Tokenize(in)); got != want {
			t.Errorf("Tokenize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKind(t *testing.T) {
	for name, want := range map[string]Kind{
		"a.MKV": KindVideo, "b.flac": KindAudio, "c.jpeg": KindImage, "d.7z": KindArchive,
		"e.pdf": KindDocument, "f": KindOther, "g.xyz": KindOther,
	} {
		if got := KindOf(name); got != want {
			t.Errorf("KindOf(%q) = %v, want %v", name, got, want)
		}
	}
	if k, ok := ParseKind("video"); !ok || k != KindVideo {
		t.Error("ParseKind(video)")
	}
}

func hashOf(s string) (h [32]byte) {
	copy(h[:], s)
	return h
}

// build indexes "owner:path" entries; each distinct path gets its own hash
// unless given as "owner:path#hash".
func build(t testing.TB, entries ...string) *Index {
	ix := New()
	for _, e := range entries {
		owner := uint32(e[0] - '0')
		p, h, _ := strings.Cut(e[2:], "#")
		if h == "" {
			h = p
		}
		dir, name := path.Split(p)
		ix.Add(Doc{Owner: owner, Share: 1, Dir: strings.TrimSuffix(dir, "/"), Name: name,
			Size: int64(len(h)), Hash: hashOf(h)})
	}
	if err := ix.Commit(); err != nil {
		t.Fatal(err)
	}
	return ix
}

func names(t testing.TB, ix *Index, q string) []string {
	t.Helper()
	res, err := ix.Search(Query{Text: q})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, g := range res.Groups {
		d := g.Docs[0]
		out = append(out, path.Join(d.Dir, d.Name))
	}
	return out
}

// TestRanking is the ranking suite: each case lists the files that must be
// found, best first, and files that must not be.
func TestRanking(t *testing.T) {
	corpus := []string{
		"1:Movies/The.Avengers.2012.1080p.BluRay.x264.mkv",
		"1:Movies/The.Avengers.Age.of.Ultron.2015.mkv",
		"1:Movies/Avengers.Assemble.mkv",
		"1:Movies/The Theory of Everything (2014).mkv",
		"1:TV/Breaking Bad/Season 1/S01E01 - Pilot.mkv",
		"1:TV/Breaking Bad/Season 1/S01E02 - Cat's in the Bag.mkv",
		"1:TV/Breaking Bad/Season 2/S02E01 - Seven Thirty-Seven.mkv",
		"1:TV/Show/Show.S01E02.720p.mkv",
		"1:TV/Show/Show S01 E02.mkv",
		"1:TV/Show/Show.S01E03.mkv",
		"1:Films/Amélie (2001).mkv",
		"1:Docs/Ångström units.pdf",
		"1:Docs/MyDocument.docx",
		"1:Docs/Pilot/notes.txt",
		"1:Docs/pilot.txt",
		"1:Movies/Star.mkv",
		"1:Movies/Stargate.mkv",
		"1:Movies/The Dark Knight (2008).mkv",
		"1:Movies/Knight of the Dark Woods.mkv",
		"1:Docs/Chernobyl.Miniseries.mkv",
		"1:Music/Queen/Don't Stop Me Now.flac",
	}
	ix := build(t, corpus...)
	for _, tc := range []struct {
		q      string
		order  []string // must appear in this relative order
		absent []string
	}{
		{q: "The Avengers", order: []string{
			"Movies/The.Avengers.2012.1080p.BluRay.x264.mkv",
			"Movies/The.Avengers.Age.of.Ultron.2015.mkv",
		}, absent: []string{"Movies/Avengers.Assemble.mkv", "Movies/The Theory of Everything (2014).mkv"}},
		{q: "the avengers 2012", order: []string{"Movies/The.Avengers.2012.1080p.BluRay.x264.mkv"},
			absent: []string{"Movies/The.Avengers.Age.of.Ultron.2015.mkv"}},
		{q: "avngers", order: []string{"Movies/Avengers.Assemble.mkv"}},  // typo
		{q: "avengers", order: []string{"Movies/Avengers.Assemble.mkv"}}, // shortest name first
		{q: "The.Avengers", order: []string{"Movies/The.Avengers.2012.1080p.BluRay.x264.mkv"}},
		{q: "theavengers", absent: []string{"Movies/Avengers.Assemble.mkv"}},
		{q: "aveng", order: []string{"Movies/Avengers.Assemble.mkv"}}, // prefix while typing
		{q: "s01e02", order: []string{"TV/Show/Show S01 E02.mkv", "TV/Show/Show.S01E02.720p.mkv"},
			absent: []string{"TV/Show/Show.S01E03.mkv"}},
		{q: "S01 E02", order: []string{"TV/Show/Show S01 E02.mkv"}},
		{q: "breaking bad s01e01", order: []string{"TV/Breaking Bad/Season 1/S01E01 - Pilot.mkv"},
			absent: []string{"TV/Breaking Bad/Season 2/S02E01 - Seven Thirty-Seven.mkv",
				"TV/Breaking Bad/Season 1/S01E02 - Cat's in the Bag.mkv"}},
		{q: "breaking bad season 2", order: []string{"TV/Breaking Bad/Season 2/S02E01 - Seven Thirty-Seven.mkv"},
			absent: []string{"TV/Breaking Bad/Season 1/S01E01 - Pilot.mkv"}},
		{q: "amelie", order: []string{"Films/Amélie (2001).mkv"}},
		{q: "ANGSTROM", order: []string{"Docs/Ångström units.pdf"}},
		{q: "my document", order: []string{"Docs/MyDocument.docx"}},
		{q: "mydocument", order: []string{"Docs/MyDocument.docx"}},
		{q: "pilot", order: []string{"Docs/pilot.txt", "Docs/Pilot/notes.txt"}}, // name beats folder
		{q: "star", order: []string{"Movies/Star.mkv", "Movies/Stargate.mkv"}},  // exact beats prefix
		{q: "dark knight", order: []string{"Movies/The Dark Knight (2008).mkv", "Movies/Knight of the Dark Woods.mkv"}},
		{q: "chernobly", order: []string{"Docs/Chernobyl.Miniseries.mkv"}}, // 9 letters: distance 2
		{q: "dont stop", order: []string{"Music/Queen/Don't Stop Me Now.flac"}},
		{q: "don't stop me", order: []string{"Music/Queen/Don't Stop Me Now.flac"}},
		{q: "queen", order: []string{"Music/Queen/Don't Stop Me Now.flac"}},
		{q: "zzzz"},
		{q: "   ...  "},
	} {
		got := names(t, ix, tc.q)
		pos := -1
		for _, want := range tc.order {
			i := slices.Index(got, want)
			if i < 0 {
				t.Errorf("%q: %q not found in %q", tc.q, want, got)
				break
			}
			if i < pos {
				t.Errorf("%q: %q ranked too high in %q", tc.q, want, got)
			}
			pos = i
		}
		for _, no := range tc.absent {
			if slices.Contains(got, no) {
				t.Errorf("%q: %q should not match (%q)", tc.q, no, got)
			}
		}
		if len(tc.order) == 0 && len(tc.absent) == 0 && len(got) != 0 {
			t.Errorf("%q: expected nothing, got %q", tc.q, got)
		}
	}
}

func TestGroupingAndFilters(t *testing.T) {
	ix := build(t,
		"1:Movies/Film.mkv#same",
		"2:Video/film (copy).mkv#same",
		"3:x/FILM.mkv#same",
		"3:y/film.mkv#same", // a second copy from the same friend
		"1:Movies/Film.srt#subs",
		"2:Audio/Film Score.flac",
	)
	res, err := ix.Search(Query{Text: "film"})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalGroups != 3 || res.TotalDocs != 6 {
		t.Fatalf("totals %+v", res)
	}
	g := res.Groups[0]
	if g.Hash != hashOf("same") || g.Owners != 3 || g.Copies != 4 || len(g.Docs) != 4 {
		t.Fatalf("group %+v", g)
	}

	only := func(q Query) []string {
		t.Helper()
		q.Text = "film"
		res, err := ix.Search(q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, g := range res.Groups {
			out = append(out, g.Docs[0].Name)
		}
		slices.Sort(out)
		return out
	}
	if got := only(Query{Kinds: []Kind{KindAudio}}); !slices.Equal(got, []string{"Film Score.flac"}) {
		t.Errorf("kind filter: %q", got)
	}
	if got := only(Query{Kinds: []Kind{KindAudio, KindDocument}}); len(got) != 2 {
		t.Errorf("two kinds: %q", got)
	}
	if got := only(Query{Allow: func(o uint32) bool { return o == 2 }}); len(got) != 2 {
		t.Errorf("owner filter: %q", got)
	}
	// Sizes are the hash (or path) lengths here.
	if got := only(Query{MinSize: 20}); !slices.Equal(got, []string{"Film Score.flac"}) {
		t.Errorf("min size: %q", got)
	}
	if got := only(Query{MaxSize: 10}); len(got) != 2 {
		t.Errorf("max size: %q", got)
	}
	if res, _ := ix.Search(Query{Text: "film", Limit: 1, MaxCopies: 2}); len(res.Groups) != 1 ||
		res.TotalGroups != 3 || len(res.Groups[0].Docs) != 2 || res.Groups[0].Copies != 4 {
		t.Errorf("limits: %+v", res)
	}
}

func TestRemoveAndCompact(t *testing.T) {
	ix := New()
	var ids []DocID
	for i := range 10000 {
		ids = append(ids, ix.Add(Doc{Owner: 1, Dir: fmt.Sprintf("d%d", i%10), Name: fmt.Sprintf("file %d.txt", i), Hash: hashOf(fmt.Sprint(i))}))
	}
	if err := ix.Commit(); err != nil {
		t.Fatal(err)
	}
	ix.Remove(ids[:9000]...) // crosses the compaction threshold
	if ix.Len() != 1000 {
		t.Fatalf("len %d", ix.Len())
	}
	if _, ok := ix.Doc(ids[0]); ok {
		t.Fatal("removed doc still there")
	}
	res, _ := ix.Search(Query{Text: "file", Limit: 100000})
	if res.TotalDocs != 1000 {
		t.Fatalf("after remove: %d", res.TotalDocs)
	}
	// Freed IDs are reused and the new documents are found, including
	// through their folder.
	id := ix.Add(Doc{Owner: 2, Dir: "fresh", Name: "new thing.txt"})
	if int(id) >= 10000 {
		t.Fatalf("id %d not reused", id)
	}
	if got := names(t, ix, "fresh thing"); !slices.Equal(got, []string{"fresh/new thing.txt"}) {
		t.Fatalf("reused: %q", got)
	}
	if got := names(t, ix, "d3 file 8003"); len(got) != 0 {
		t.Fatalf("removed file found: %q", got)
	}
	if got := names(t, ix, "d3 file 9993"); len(got) != 1 {
		t.Fatalf("kept file: %q", got)
	}
}

var vocab = strings.Fields(`the a of and in to my new old best live remix edit final draft
	star war wars trek dark knight night day sun moon blue red green black white house home
	world earth fire water ice storm city road river ocean mountain dream love life death
	king queen prince lord ring rings return empire hope force awakens avengers avenger
	marvel spider man iron hulk thor captain america guardians galaxy matrix reloaded
	revolutions alien aliens predator terminator judgment robot machine ghost shell
	breaking bad better call saul wire sopranos office friends seinfeld lost heroes
	season episode part chapter volume disc track album single collection complete
	holiday vacation summer winter spring autumn photo photos picture image scan backup
	report invoice letter notes manual guide book ebook paper thesis project code source`)

var exts = strings.Fields("mkv mp4 avi flac mp3 jpg png pdf epub zip txt docx")

// synth makes n pseudo-random file entries spread over several owners.
func synth(n int, owners int) []Doc {
	r := rand.New(rand.NewPCG(1, 2))
	docs := make([]Doc, n)
	for i := range docs {
		var name []string
		for range 2 + r.IntN(5) {
			name = append(name, vocab[r.IntN(len(vocab))])
		}
		if r.IntN(3) == 0 {
			name = append(name, fmt.Sprintf("S%02dE%02d", 1+r.IntN(8), 1+r.IntN(24)))
		}
		if r.IntN(2) == 0 {
			name = append(name, fmt.Sprint(1950+r.IntN(75)))
		}
		sep := []string{".", " ", "_", " - "}[r.IntN(4)]
		dir := fmt.Sprintf("%s/%s %d", vocab[r.IntN(len(vocab))], vocab[r.IntN(len(vocab))], r.IntN(400))
		// About one file in three is shared by several owners.
		content := r.IntN(n * 2 / 3)
		docs[i] = Doc{
			Owner: uint32(r.IntN(owners)),
			Share: 1,
			Dir:   dir,
			Name:  strings.Join(name, sep) + "." + exts[r.IntN(len(exts))],
			Size:  int64(content) * 7919,
			Hash:  hashOf(fmt.Sprint(content)),
		}
	}
	return docs
}

var benchQueries = []string{"the avengers", "avngers", "star wars return", "breaking bad s01e02",
	"photo", "dark knight 2008", "s", "matrix reloaded", "complete collection", "spid"}

// TestSearchSpeed checks the Phase 3 target (< 50 ms on 500k entries) when
// run with RELVIA_SEARCH_SPEED=1, outside -race. It logs timings otherwise
// with a smaller corpus.
func TestSearchSpeed(t *testing.T) {
	n := 50000
	if testing.Short() {
		t.Skip("short")
	}
	if speedCheck {
		n = 500000
	}
	ix := New()
	start := time.Now()
	ix.AddBatch(synth(n, 5))
	if err := ix.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Logf("indexed %d entries in %v", n, time.Since(start))
	for _, q := range benchQueries {
		start := time.Now()
		res, err := ix.Search(Query{Text: q})
		if err != nil {
			t.Fatal(err)
		}
		el := time.Since(start)
		t.Logf("%-22q %6d docs %6d groups in %v", q, res.TotalDocs, res.TotalGroups, el)
		if speedCheck && el > 50*time.Millisecond {
			t.Errorf("%q took %v", q, el)
		}
	}
}

func BenchmarkSearch500k(b *testing.B) {
	ix := New()
	ix.AddBatch(synth(500000, 5))
	if err := ix.Commit(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if _, err := ix.Search(Query{Text: benchQueries[i%len(benchQueries)]}); err != nil {
			b.Fatal(err)
		}
	}
}
