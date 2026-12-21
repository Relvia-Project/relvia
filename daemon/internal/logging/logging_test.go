// SPDX-License-Identifier: GPL-3.0-or-later

package logging

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// crashTestEnv makes the test binary act as a daemon for TestCaptureCrashes:
// "panic" captures crashes and panics in a goroutine, "start" only captures
// them and prints the previous report's path.
const (
	crashTestEnv    = "RELVIA_CRASH_TEST"
	crashTestDirEnv = "RELVIA_CRASH_TEST_DIR"
)

func TestCaptureCrashes(t *testing.T) {
	if mode := os.Getenv(crashTestEnv); mode != "" {
		previous, err := CaptureCrashes(os.Getenv(crashTestDirEnv))
		if err != nil {
			fmt.Fprintln(os.Stderr, "CaptureCrashes:", err)
			os.Exit(3)
		}
		if mode == "panic" {
			go func() { panic("crash test") }()
			select {}
		}
		fmt.Print(previous)
		os.Exit(0)
	}

	dir := t.TempDir()
	run := func(mode string) (string, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCaptureCrashes$")
		cmd.Env = append(os.Environ(), crashTestEnv+"="+mode, crashTestDirEnv+"="+dir)
		out, err := cmd.Output()
		return string(out), err
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	isReport := func(s string) bool {
		return strings.Contains(s, "panic: crash test") && strings.Contains(s, "goroutine ")
	}

	var exit *exec.ExitError
	if _, err := run("panic"); !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("crashing run: %v, want exit status 2", err)
	}
	if got := read(CrashFile); !isReport(got) {
		t.Fatalf("%s after a crash = %q", CrashFile, got)
	}

	// The next start moves the report aside and says where it is.
	previous, err := run("start")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, PreviousCrashFile); previous != want {
		t.Fatalf("previous = %q, want %q", previous, want)
	}
	if !isReport(read(PreviousCrashFile)) || read(CrashFile) != "" {
		t.Fatalf("after restart: %s = %q, %s = %q", PreviousCrashFile, read(PreviousCrashFile),
			CrashFile, read(CrashFile))
	}

	// A start after a clean run reports nothing and keeps the old report.
	if previous, err := run("start"); err != nil || previous != "" {
		t.Fatalf("clean restart: previous = %q, %v", previous, err)
	}
	if !isReport(read(PreviousCrashFile)) {
		t.Fatal("old report lost after a clean restart")
	}
}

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
