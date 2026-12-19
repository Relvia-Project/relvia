// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func TestSetupDone(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	if st := call[api.Status](t, c, "daemon.status", nil); st.SetupDone {
		t.Fatal("a new daemon is already set up")
	}
	if st := call[api.Status](t, c, "daemon.setupComplete", nil); !st.SetupDone {
		t.Fatal("daemon.setupComplete didn't mark setup done")
	}
	stop()
	c, _ = startDaemonIn(t, dir, "")
	if st := call[api.Status](t, c, "daemon.status", nil); !st.SetupDone {
		t.Fatal("setup not done after a restart")
	}

	// A daemon set up before the wizard existed (it has shares) counts as
	// set up.
	dir = t.TempDir()
	c, stop = startDaemonIn(t, dir, "")
	call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: t.TempDir()})
	stop()
	c, _ = startDaemonIn(t, dir, "")
	if st := call[api.Status](t, c, "daemon.status", nil); !st.SetupDone {
		t.Fatal("a daemon with shares isn't counted as set up")
	}
}
