// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package secretfile

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// daclOf returns a file's DACL as SDDL.
func daclOf(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// TestRestrict: written files, and existing files restricted afterwards,
// get a protected DACL with only the current user and SYSTEM, not what
// their folder grants.
func TestRestrict(t *testing.T) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// Round-trip through a security descriptor: Windows writes some SIDs as
	// aliases (the built-in Administrator, which CI runners use, is "LA"),
	// and so does daclOf.
	sd, err := windows.SecurityDescriptorFromString("D:PAI(A;;FA;;;" + u.User.Sid.String() + ")(A;;FA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	want := sd.String()
	dir := t.TempDir()

	written := filepath.Join(dir, "key.pem")
	if err := Write(written, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := daclOf(t, written); got != want {
		t.Fatalf("written file: DACL %s, want %s", got, want)
	}

	existing := filepath.Join(dir, "old.pem")
	if err := os.WriteFile(existing, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := daclOf(t, existing); got == want {
		t.Fatalf("a plain file already has the restricted DACL; the test proves nothing")
	}
	if err := Restrict(existing); err != nil {
		t.Fatal(err)
	}
	if got := daclOf(t, existing); got != want {
		t.Fatalf("restricted file: DACL %s, want %s", got, want)
	}
}
