// SPDX-License-Identifier: GPL-3.0-or-later

package tlsutil

import (
	"bytes"
	"crypto/ecdsa"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateIsStable(t *testing.T) {
	dir := t.TempDir()
	cp, kp := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	c1, err := LoadOrCreate(cp, kp, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c1.PrivateKey.(*ecdsa.PrivateKey); !ok {
		t.Fatalf("key type %T, want ECDSA", c1.PrivateKey)
	}
	c2, err := LoadOrCreate(cp, kp, "test")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(Fingerprint(c1), Fingerprint(c2)) {
		t.Fatal("certificate changed on reload")
	}
	if got := FormatFingerprint([]byte{0xab, 0x01, 0xff}); got != "AB:01:FF" {
		t.Fatalf("FormatFingerprint = %q", got)
	}
}
