// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"slices"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
)

func TestIndexSettings(t *testing.T) {
	home := t.TempDir()
	c, stop := startDaemonIn(t, home, "")
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.txt": "a", "b.log": "b", "Logs/c.txt": "c", "keep.bin": "k"})
	sh := call[api.Share](t, c, "shares.add", api.ShareAddParams{Path: dir})
	files := func() int64 { s, _ := shareByID(t, c, sh.ID); return s.Files }
	eventually(t, "indexed", func() bool { return files() == 4 })

	st := call[api.IndexSettings](t, c, "index.getSettings", nil)
	if len(st.Ignore) != 0 || !slices.Contains(st.DefaultIgnore, "*.tmp") || st.RescanMinutes != 360 {
		t.Fatalf("defaults %+v", st)
	}
	for _, bad := range [][]string{{"a/b"}, {"[x"}, {`a\b`}} {
		if err := c.Call(ctxT(t), "index.setSettings", api.IndexSettingsParams{Ignore: &bad}, nil); rpcCode(err) != control.CodeInvalidParams {
			t.Fatalf("pattern %q accepted: %v", bad, err)
		}
	}
	ignore := []string{"*.LOG", " logs ", "*.log", ""}
	never := 0
	st = call[api.IndexSettings](t, c, "index.setSettings", api.IndexSettingsParams{Ignore: &ignore, RescanMinutes: &never})
	if !slices.Equal(st.Ignore, []string{"*.LOG", "logs"}) || st.RescanMinutes != 0 {
		t.Fatalf("set %+v", st)
	}
	eventually(t, "ignored files dropped", func() bool { return files() == 2 })

	stop()
	c, _ = startDaemonIn(t, home, "")
	st = call[api.IndexSettings](t, c, "index.getSettings", nil)
	if len(st.Ignore) != 2 || st.RescanMinutes != 0 {
		t.Fatalf("after restart %+v", st)
	}
	if s, _ := shareByID(t, c, sh.ID); s.DefaultRescanMinutes != 0 {
		t.Fatalf("share default rescan %d", s.DefaultRescanMinutes)
	}
	eventually(t, "still ignored after restart", func() bool { s, _ := shareByID(t, c, sh.ID); return s.Files == 2 })
	none := []string{}
	call[api.IndexSettings](t, c, "index.setSettings", api.IndexSettingsParams{Ignore: &none})
	eventually(t, "files back", func() bool { s, _ := shareByID(t, c, sh.ID); return s.Files == 4 })
}
