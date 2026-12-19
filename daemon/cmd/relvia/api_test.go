// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"strings"
	"testing"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo"
)

func TestCheckAPI(t *testing.T) {
	if err := checkAPI(api.Status{Version: "1.0", APIVersion: buildinfo.APIVersion}); err != nil {
		t.Fatalf("same version refused: %v", err)
	}
	for _, v := range []int{buildinfo.APIVersion - 1, buildinfo.APIVersion + 1} {
		err := checkAPI(api.Status{Version: "9.9", APIVersion: v})
		if err == nil || !strings.Contains(err.Error(), "relviad 9.9") {
			t.Fatalf("API %d: %v", v, err)
		}
	}
}

func TestNeedFeature(t *testing.T) {
	st := api.Status{Version: "1.0", Features: []string{"friends.rejectAll"}}
	if err := needFeature(st, "friends.rejectAll"); err != nil {
		t.Fatal(err)
	}
	if err := needFeature(st, "something.newer"); err == nil || !strings.Contains(err.Error(), "update the daemon") {
		t.Fatalf("missing feature: %v", err)
	}
}
