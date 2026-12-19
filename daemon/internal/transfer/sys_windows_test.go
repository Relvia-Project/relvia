// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"os"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
)

// TestMarkOfTheWeb: a finished download carries the Mark of the Web, so
// Windows warns before running it.
func TestMarkOfTheWeb(t *testing.T) {
	alice, bob := newNode(t), newNode(t)
	connect(t, alice, bob)
	data := randomData(2*index.ChunkSize + 5)
	f := alice.addFile("setup.exe", data)
	in := bob.waitState(bob.download(alice, f, "setup.exe"), StateCompleted)
	checkFile(t, in.Path, data)
	zone, err := os.ReadFile(in.Path + ":Zone.Identifier")
	if err != nil || string(zone) != zoneInternet {
		t.Fatalf("Zone.Identifier %q, %v", zone, err)
	}
}
