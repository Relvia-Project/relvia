// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"fmt"
	"strings"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/config"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

// TestRestartDuringScan: importing an identity restarts the daemon in
// process while a share is being indexed. The old run's scans stop before
// its database closes, and the new run indexes the share.
func TestRestartDuringScan(t *testing.T) {
	other := startDaemon(t, "")
	exp := call[api.IdentityExport](t, other, "identity.export", api.IdentityExportParams{})

	home := t.TempDir()
	c, _ := startDaemonIn(t, home, "")
	const n = 40
	files := map[string]string{}
	for i := range n {
		files[fmt.Sprintf("f%02d.bin", i)] = strings.Repeat(string(rune('a'+i%26)), 300_000+i)
	}
	dir := t.TempDir()
	writeFiles(t, dir, files)
	call[api.IndexStatus](t, c, "index.pause", nil)
	sh := call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: dir, Name: "Big"})
	eventually(t, "scan under way", func() bool {
		st := call[api.IndexStatus](t, c, "index.status", nil)
		return st.State == "paused" && st.FilesTotal > 0
	})

	res := call[api.IdentityImport](t, c, "identity.import", api.IdentityImportParams{Data: exp.Data})
	if !res.Restarting {
		t.Fatalf("import %+v", res)
	}
	paths, _ := config.ResolvePaths(home)
	var c2 *control.Client
	eventually(t, "daemon back", func() bool {
		cl, err := control.Dial(ctxT(t), control.DefaultEndpoint(paths))
		if err != nil {
			return false
		}
		var id api.Identity
		if cl.Call(ctxT(t), "identity.get", nil, &id) != nil || id.Fingerprint != exp.Fingerprint {
			cl.Close()
			return false
		}
		c2 = cl
		return true
	})
	defer c2.Close()
	call[api.IndexStatus](t, c2, "index.resume", nil)
	eventually(t, "share indexed", func() bool { s, _ := shareByID(t, c2, sh.ID); return s.Files == n })
}
