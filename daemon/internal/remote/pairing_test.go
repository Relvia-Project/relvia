// SPDX-License-Identifier: GPL-3.0-or-later

package remote

import (
	"bytes"
	"encoding/hex"
	"slices"
	"testing"
	"time"
)

func TestNormalizeCode(t *testing.T) {
	// Shared with the GUI's pairing test; keep in sync.
	cases := map[string]string{
		"7KQ2-MD4X-9HFA":    "7KQ2MD4X9HFA",
		"7kq2 md4x 9hfa":    "7KQ2MD4X9HFA",
		"7KQ2MD4X9HFA":      "7KQ2MD4X9HFA",
		"IL0O-0000-0000":    "110000000000",
		" 7KQ2-MD4X-9HFA\t": "7KQ2MD4X9HFA",
	}
	for in, want := range cases {
		got, ok := NormalizeCode(in)
		if !ok || got != want {
			t.Errorf("NormalizeCode(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "7KQ2-MD4X-9HF", "7KQ2-MD4X-9HFAA", "7KQ2-MD4X-9HFU", "7KQ2_MD4X_9HFA"} {
		if got, ok := NormalizeCode(bad); ok {
			t.Errorf("NormalizeCode(%q) = %q, accepted", bad, got)
		}
	}
}

func TestNewCodeFormat(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		c := NewCode()
		if len(c) != 14 || c[4] != '-' || c[9] != '-' {
			t.Fatalf("bad format %q", c)
		}
		if _, ok := NormalizeCode(c); !ok {
			t.Fatalf("generated code %q doesn't normalize", c)
		}
		if seen[c] {
			t.Fatalf("duplicate code %q", c)
		}
		seen[c] = true
	}
}

func TestProofVectors(t *testing.T) {
	// Fixed vectors shared with the GUI (tst_pairing.cpp).
	fp := bytes.Repeat([]byte{0xAB}, 32)
	if got := hex.EncodeToString(ControllerProof("7KQ2MD4X9HFA", fp)); got != controllerVector {
		t.Errorf("controller proof = %s", got)
	}
	if got := hex.EncodeToString(DaemonProof("7KQ2MD4X9HFA", fp)); got != daemonVector {
		t.Errorf("daemon proof = %s", got)
	}
}

func TestRedeem(t *testing.T) {
	c := NewCodes()
	now := time.Unix(1_000_000, 0)
	c.now = func() time.Time { return now }
	fp := []byte("fingerprint")

	code, exp := c.Create()
	if !exp.Equal(now.Add(CodeTTL)) {
		t.Fatalf("expiry %v", exp)
	}
	norm, _ := NormalizeCode(code)

	// Wrong fingerprint (MITM) fails.
	if _, ok, _ := c.Redeem(ControllerProof(norm, []byte("other")), fp, "10.0.0.1"); ok {
		t.Fatal("proof over another fingerprint accepted")
	}
	got, ok, _ := c.Redeem(ControllerProof(norm, fp), fp, "10.0.0.1")
	if !ok || got != norm {
		t.Fatalf("valid proof rejected")
	}
	// Single use.
	if _, ok, _ := c.Redeem(ControllerProof(norm, fp), fp, "10.0.0.1"); ok {
		t.Fatal("code reused")
	}

	// Expiry.
	code, _ = c.Create()
	norm, _ = NormalizeCode(code)
	now = now.Add(CodeTTL)
	if _, ok, _ := c.Redeem(ControllerProof(norm, fp), fp, "10.0.0.1"); ok {
		t.Fatal("expired code accepted")
	}
}

func TestRedeemFailureLimit(t *testing.T) {
	c := NewCodes()
	fp := []byte("fp")
	code, _ := c.Create()
	norm, _ := NormalizeCode(code)
	for i := 1; i <= MaxPairingFailures; i++ {
		from := "10.0.0.9"
		if i == MaxPairingFailures {
			from = "10.0.0.2"
		}
		_, ok, revokedBy := c.Redeem([]byte("garbage"), fp, from)
		if ok {
			t.Fatal("garbage accepted")
		}
		if (revokedBy != nil) != (i == MaxPairingFailures) {
			t.Fatalf("attempt %d: revokedBy=%v", i, revokedBy)
		}
		// The sources of the failures, most first.
		if want := []FailedSource{{"10.0.0.9", MaxPairingFailures - 1}, {"10.0.0.2", 1}}; revokedBy != nil && !slices.Equal(revokedBy, want) {
			t.Fatalf("revokedBy %v, want %v", revokedBy, want)
		}
	}
	if c.Active() != 0 {
		t.Fatal("codes not revoked after too many failures")
	}
	if _, ok, _ := c.Redeem(ControllerProof(norm, fp), fp, "10.0.0.1"); ok {
		t.Fatal("revoked code accepted")
	}

	// A new code starts the count, and the sources, afresh.
	c.Redeem([]byte("garbage"), fp, "10.0.0.8")
	c.Create()
	var revokedBy []FailedSource
	for range MaxPairingFailures {
		_, _, revokedBy = c.Redeem([]byte("garbage"), fp, "10.0.0.3")
	}
	if want := []FailedSource{{"10.0.0.3", MaxPairingFailures}}; !slices.Equal(revokedBy, want) {
		t.Fatalf("after a new code: revokedBy %v, want %v", revokedBy, want)
	}
}

func TestFailureLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := newFailureLimiter(3, time.Minute)
	l.now = func() time.Time { return now }
	for range 3 {
		if l.Blocked("192.0.2.1:1000") {
			t.Fatal("blocked too early")
		}
		l.Fail("192.0.2.1:1000")
	}
	if !l.Blocked("192.0.2.1:2000") { // same host, different port
		t.Fatal("not blocked after 3 failures")
	}
	if l.Blocked("192.0.2.2:1000") {
		t.Fatal("other host blocked")
	}
	now = now.Add(time.Minute + time.Second)
	if l.Blocked("192.0.2.1:1000") {
		t.Fatal("still blocked after window")
	}
}

func TestTokens(t *testing.T) {
	tok, hash := NewToken()
	if len(tok) != 43 || !bytes.Equal(HashToken(tok), hash) {
		t.Fatalf("token %q", tok)
	}
	tok2, _ := NewToken()
	if tok == tok2 {
		t.Fatal("tokens repeat")
	}
}

// Computed independently with:
//
//	{ printf 'relvia-pair-v1/controller\000'; printf 'ab%.0s' $(seq 32) | xxd -r -p; } |
//	  openssl dgst -sha256 -mac HMAC -macopt key:7KQ2MD4X9HFA
const (
	controllerVector = "7e33fa7d7cc4ad247d3de612212ce58dfc611ca18f73ae1be3a6258ec0f15828"
	daemonVector     = "6a410e8d3b493955e1270026f6c889bf77491744ecf0c124efe77eb5306311cc"
)
