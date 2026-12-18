// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestSafeName(t *testing.T) {
	long := strings.Repeat("a", 300) + ".mkv"
	longW := strings.Repeat("é", 300) + ".mkv" // 2 bytes, 1 UTF-16 unit each
	tests := []struct {
		in, windows, linux string
	}{
		{"film.mkv", "film.mkv", "film.mkv"},
		{`a<b>c:d"e|f?g*h\i.txt`, "a_b_c_d_e_f_g_h_i.txt", `a<b>c:d"e|f?g*h\i.txt`},
		{"a/b", "a_b", "a_b"},
		{"tab\there", "tab_here", "tab\there"},
		{"nul\x00byte", "nul_byte", "nul_byte"},
		{"trailing. . ", "trailing", "trailing. . "},
		{"...", "_", "..."},
		{".", "_", "_"},
		{"..", "_", "_"},
		{"", "_", "_"},
		{"CON", "_CON", "CON"},
		{"con.txt", "_con.txt", "con.txt"},
		{"Nul .tar.gz", "_Nul .tar.gz", "Nul .tar.gz"},
		{"COM1.log", "_COM1.log", "COM1.log"},
		{"LPT9", "_LPT9", "LPT9"},
		{"COM¹", "_COM¹", "COM¹"},
		{"COM10", "COM10", "COM10"},
		{"CONSOLE.txt", "CONSOLE.txt", "CONSOLE.txt"},
		{"bad\xffutf8", "bad�utf8", "bad�utf8"},
		{".hidden", ".hidden", ".hidden"},
	}
	for _, tc := range tests {
		if got := SafeName(tc.in, "windows"); got != tc.windows {
			t.Errorf("windows %q: got %q, want %q", tc.in, got, tc.windows)
		}
		if got := SafeName(tc.in, "linux"); got != tc.linux {
			t.Errorf("linux %q: got %q, want %q", tc.in, got, tc.linux)
		}
	}

	for _, goos := range []string{"windows", "linux"} {
		got := SafeName(long, goos)
		if len(got) != 255 || !strings.HasSuffix(got, ".mkv") {
			t.Errorf("%s long name: %d %q", goos, len(got), got[len(got)-8:])
		}
	}
	gotW := SafeName(longW, "windows")
	if n := len(utf16.Encode([]rune(gotW))); n != 255 || !strings.HasSuffix(gotW, ".mkv") {
		t.Errorf("windows long name: %d units", n)
	}
	gotL := SafeName(longW, "linux")
	if len(gotL) > 255 || !strings.HasSuffix(gotL, ".mkv") || !strings.HasPrefix(gotL, "é") {
		t.Errorf("linux long name: %d bytes", len(gotL))
	}
	// A cut through a multi-byte character must not leave half of it.
	if strings.ContainsRune(gotL, '�') {
		t.Error("linux long name split a character")
	}
}

func TestSafeRelDir(t *testing.T) {
	got := SafeRelDir("/TV/Show: The Return//Season 1./", "windows")
	want := filepath.Join("TV", "Show_ The Return", "Season 1")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if SafeRelDir("", "linux") != "" {
		t.Fatal("empty dir")
	}
	if got := SafeRelDir("a/../b", "linux"); got != filepath.Join("a", "_", "b") {
		t.Fatalf("dot-dot: %q", got)
	}
}

func TestFreePath(t *testing.T) {
	dir := t.TempDir()
	p, err := freePath(dir, "film.mkv", false)
	if err != nil || p != filepath.Join(dir, "film.mkv") {
		t.Fatal(p, err)
	}
	for _, n := range []string{"film.mkv", "film (1).mkv", ".bashrc"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := freePath(dir, "film.mkv", false); p != filepath.Join(dir, "film (2).mkv") {
		t.Fatal(p)
	}
	if p, _ := freePath(dir, ".bashrc", false); p != filepath.Join(dir, ".bashrc (1)") {
		t.Fatal(p)
	}
}
