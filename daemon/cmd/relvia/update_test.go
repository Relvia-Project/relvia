// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"strings"
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

func TestPrintUpdate(t *testing.T) {
	checked := time.Date(2027, 2, 2, 10, 0, 0, 0, time.UTC)
	var b strings.Builder
	err := printUpdate(&b, api.UpdateStatus{
		Check: true, ManifestURL: "https://relvia.drakai.xyz/update/v1.json", Current: "1.3.2",
		Packaging: "docker", Latest: "1.4.0", Released: "2027-02-01", Security: true,
		URL: "https://relvia.drakai.xyz/releases/1.4.0", Available: true, CheckedAt: &checked,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"on, once a day", "1.3.2 (Docker image)", "1.4.0, released 2027-02-01 (fixes a security problem)",
		"Relvia 1.4.0 is available: pull the new image", "https://relvia.drakai.xyz/releases/1.4.0"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, b.String())
		}
	}

	b.Reset()
	if err := printUpdate(&b, api.UpdateStatus{Current: "1.3.2", Error: "couldn't reach relvia.drakai.xyz: timeout"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"off (turn on with relvia update on)", "not known yet", "Couldn't check:  couldn't reach"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "is available") {
		t.Errorf("offers an update without one:\n%s", b.String())
	}
}
