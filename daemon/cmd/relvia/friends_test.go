// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func TestSharedText(t *testing.T) {
	size := formatBytes(1000)
	for _, c := range []struct {
		f    api.Friend
		want string
	}{
		{api.Friend{ListState: "none"}, "-"},
		{api.Friend{ListState: "syncing"}, "receiving list…"},
		{api.Friend{ListState: "synced", SharedFiles: 1, SharedBytes: 1000}, "1 file, " + size},
		{api.Friend{ListState: "synced", SharedFiles: 2, SharedBytes: 1000}, "2 files, " + size},
		{api.Friend{ListState: "error", SharedFiles: 1, SharedBytes: 1000}, "1 file, " + size + " (update failed)"},
	} {
		if got := sharedText(c.f); got != c.want {
			t.Errorf("%+v: %q, want %q", c.f, got, c.want)
		}
	}
}
