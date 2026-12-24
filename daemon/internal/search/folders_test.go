// SPDX-License-Identifier: GPL-3.0-or-later

package search

import (
	"fmt"
	"slices"
	"testing"
)

func folders(t *testing.T, ix *Index, q Query) []string {
	t.Helper()
	res, err := ix.Search(q)
	if err != nil {
		t.Fatal(err)
	}
	if q.Limit == 0 && res.TotalFolders != len(res.Folders) {
		t.Errorf("%q: total %d, %d listed", q.Text, res.TotalFolders, len(res.Folders))
	}
	var out []string
	for _, f := range res.Folders {
		out = append(out, fmt.Sprintf("%d:%s", f.Owner, f.Dir))
	}
	return out
}

func TestFolders(t *testing.T) {
	ix := build(t,
		"1:TV/Breaking Bad/Season 1/S01E01.mkv",
		"1:TV/Breaking Bad/Season 1/S01E02.mkv",
		"1:TV/Breaking Bad/Season 2/S02E01.mkv",
		"1:TV/Breaking Bad Extras/interview.mp3",
		"2:Breaking.Bad.S01/e01.mkv",
		"1:Music/Pink Floyd/The Wall/CD1/01.flac",
		"1:Music/Pink Floyd/Animals/cover.jpg",
		"1:breaking bad.txt",
	)
	video := []Kind{KindVideo}
	for _, c := range []struct {
		q    Query
		want []string
	}{
		// Not the seasons in it, whose own names don't match.
		{Query{Text: "breaking bad"}, []string{"1:TV/Breaking Bad", "2:Breaking.Bad.S01", "1:TV/Breaking Bad Extras"}},
		{Query{Text: "braking bad", Limit: 1}, []string{"1:TV/Breaking Bad"}},
		{Query{Text: "breaking bad season 2"}, []string{"1:TV/Breaking Bad/Season 2"}},
		{Query{Text: "breaking bad s01"}, []string{"2:Breaking.Bad.S01"}},
		{Query{Text: "pink floyd wall"}, []string{"1:Music/Pink Floyd/The Wall"}},
		{Query{Text: "wall animals"}, nil},
		{Query{Text: "cover"}, nil},
		{Query{Text: "tv"}, []string{"1:TV"}},
		// Filters: folders with such a file, at any depth.
		{Query{Text: "breaking bad", Kinds: video}, []string{"1:TV/Breaking Bad", "2:Breaking.Bad.S01"}},
		{Query{Text: "pink floyd", Kinds: video}, nil},
		{Query{Text: "breaking bad", MinSize: 1000}, nil},
		{Query{Text: "breaking bad", Allow: func(o uint32) bool { return o == 2 }}, []string{"2:Breaking.Bad.S01"}},
	} {
		if got := folders(t, ix, c.q); !slices.Equal(got, c.want) {
			t.Errorf("%+v: got %q, want %q", c.q, got, c.want)
		}
	}
	if res, _ := ix.Search(Query{Text: "breaking bad", Limit: 1}); len(res.Folders) != 1 || res.TotalFolders != 3 {
		t.Errorf("limit: %d of %d", len(res.Folders), res.TotalFolders)
	}

	// Folders go with their last file, before and after compaction.
	for i := range ix.docs {
		if ix.docs[i].Owner == 2 {
			ix.Remove(DocID(i))
		}
	}
	for range 2 {
		if got := folders(t, ix, Query{Text: "bad s01"}); got != nil {
			t.Errorf("after removal: %q", got)
		}
		ix.Compact()
	}
}

func TestMatchNames(t *testing.T) {
	got, err := MatchNames("film", []string{"Music", "Films", "Old films", "Films"})
	if err != nil || len(got) != 3 || got[1] != got[3] || got[1] <= got[2] || got[2] == 0 {
		t.Errorf("got %v, %v", got, err)
	}
}
