// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func TestLogLevel(t *testing.T) {
	dir := t.TempDir()
	c, stop := startDaemonIn(t, dir, "")
	if got := call[api.LogTail](t, c, "log.tail", api.LogTailParams{}); got.Level != "info" || got.Lines == nil {
		t.Fatalf("log.tail = %+v", got)
	}
	if err := c.Call(ctxT(t), "log.setLevel", api.LogLevelParams{Level: "loud"}, nil); rpcCode(err) == 0 {
		t.Fatalf("bad level accepted: %v", err)
	}
	if got := call[api.LogTail](t, c, "log.setLevel", api.LogLevelParams{Level: "DEBUG"}); got.Level != "debug" {
		t.Fatalf("log.setLevel = %+v", got)
	}
	if st := call[api.Status](t, c, "daemon.status", nil); st.LogDir == "" {
		t.Fatal("status has no logDir")
	}
	stop()

	c, _ = startDaemonIn(t, dir, "")
	if got := call[api.LogTail](t, c, "log.tail", nil); got.Level != "debug" {
		t.Fatalf("level after restart = %q", got.Level)
	}
}
