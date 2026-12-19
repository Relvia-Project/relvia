// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"testing"

	"git.drakia.xyz/Relvia/slop/daemon/internal/index"
)

// TestPartNamesOfDuplicates: identical files in one Add get numbered part
// files, and a big batch of them doesn't take quadratic time.
func TestPartNamesOfDuplicates(t *testing.T) {
	n := newNode(t)
	root := index.RootHash(0, nil)
	reqs := make([]Request, 20_000)
	for i := range reqs {
		reqs[i] = Request{RootHash: root, Name: "empty.txt", Dir: n.dir, PartDir: n.dir, Source: n.id.ID}
	}
	dls, err := n.m.Add(context.Background(), nil, reqs)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(n.dir, hex.EncodeToString(root))
	for i, want := range map[int]string{0: base + ".part", 1: base + "-2.part", 19_999: base + "-20000.part"} {
		if dls[i].PartPath != want {
			t.Errorf("part %d: %s, want %s", i, dls[i].PartPath, want)
		}
	}
}
