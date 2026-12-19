// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package secretfile

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// Restrict gives path a protected DACL (nothing inherited from its folder)
// that grants access only to the current user and SYSTEM. File modes
// don't do this on Windows.
func Restrict(path string) error {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("current user: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)", u.User.Sid))
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
