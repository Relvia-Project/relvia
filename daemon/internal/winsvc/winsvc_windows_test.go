// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package winsvc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestCheckNotWritable: the service's program and folder are refused when
// ordinary users may change them, and accepted when only their owner may
// (as in a profile folder or Program Files).
func TestCheckNotWritable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "relviad.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only us and SYSTEM, as an installer's folder would be for admins.
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	private := func(path string) string {
		inherit := "" // inheritance flags are for folders only
		if path == dir {
			inherit = "OICI"
		}
		return "D:P(A;" + inherit + ";FA;;;SY)(A;" + inherit + ";FA;;;" + u.User.Sid.String() + ")"
	}
	if err := setDACL(dir, private(dir), true); err != nil {
		t.Fatal(err)
	}
	if err := checkNotWritable(dir); err != nil {
		t.Fatalf("private folder refused: %v", err)
	}
	if err := checkNotWritable(exe); err != nil {
		t.Fatalf("private program refused: %v", err)
	}
	// Where the installer puts it.
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		if err := checkNotWritable(pf); err != nil {
			t.Fatalf("Program Files refused: %v", err)
		}
	}

	for _, tc := range []struct{ name, path, ace string }{
		{"Users may write the program", exe, "(A;;0x12019f;;;BU)"},          // read and write
		{"Everyone may replace the program", exe, "(A;;SD;;;WD)"},           // delete
		{"Users may add files to the folder", dir, "(A;;0x100002;;;BU)"},    // add file
		{"Authenticated Users may delete in it", dir, "(A;;0x100040;;;AU)"}, // delete child
	} {
		if err := setDACL(tc.path, private(tc.path)+tc.ace, true); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		err := checkNotWritable(tc.path)
		if err == nil || !strings.Contains(err.Error(), "Program Files") {
			t.Errorf("%s: got %v, want a refusal", tc.name, err)
		}
		if err := setDACL(tc.path, private(tc.path), true); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSessionUser: the user signed in to this session resolves to an
// account (on a desktop, the one running the tests).
func TestSessionUser(t *testing.T) {
	name, err := sessionUser()
	if err != nil {
		t.Skipf("no user signed in to this session (%v)", err)
	}
	if _, full, err := resolveUser(name); err != nil {
		t.Fatalf("session user %q doesn't resolve: %v", name, err)
	} else {
		t.Logf("session user %s", full)
	}
}

// TestStatusNotInstalled: asking about a service that isn't installed
// needs no administrator rights and says so.
func TestStatusNotInstalled(t *testing.T) {
	st, err := Status()
	if err == nil {
		t.Skipf("the %s service is installed on this computer (%s)", Name, st)
	}
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Status: %v, want ErrNotInstalled", err)
	}
}
