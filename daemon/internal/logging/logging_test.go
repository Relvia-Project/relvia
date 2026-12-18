// SPDX-License-Identifier: GPL-3.0-or-later

package logging

import (
	"fmt"
	"strings"
	"testing"
)

func TestRing(t *testing.T) {
	r := NewRing(3)
	fmt.Fprint(r, "one\r\ntwo\nthr")
	if got, next := r.After(0, 0); len(got) != 2 || got[1].Text != "two" || next != 2 {
		t.Fatalf("After(0) = %v, %d", got, next)
	}
	fmt.Fprint(r, "ee\nfour\nfive\n")
	got, next := r.After(0, 0)
	if len(got) != 3 || got[0].Text != "three" || got[2].Seq != 5 || next != 5 {
		t.Fatalf("after wrap: %v, %d", got, next)
	}
	if got, _ := r.After(4, 0); len(got) != 1 || got[0].Text != "five" {
		t.Fatalf("After(4) = %v", got)
	}
	if got, _ := r.After(0, 2); len(got) != 2 || got[0].Text != "four" {
		t.Fatalf("After(0, 2) = %v", got)
	}
	if got, next := r.After(5, 0); len(got) != 0 || next != 5 {
		t.Fatalf("After(5) = %v, %d", got, next)
	}
	fmt.Fprintln(r, strings.Repeat("x", 3*maxLine))
	if got, _ := r.After(5, 0); len(got) != 1 || len(got[0].Text) != maxLine {
		t.Fatalf("long line kept as %d bytes", len(got[0].Text))
	}
}
