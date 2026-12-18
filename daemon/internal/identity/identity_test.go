// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLoadOrCreatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity-key.pem")
	a, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID || !bytes.Equal(a.Private, b.Private) {
		t.Fatal("reloaded identity differs")
	}
	c, err := LoadOrCreate(filepath.Join(t.TempDir(), "other.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == a.ID {
		t.Fatal("two new identities are equal")
	}
}

func TestPeerIDForms(t *testing.T) {
	id, _ := Generate()
	s := id.ID.String()
	if len(s) != 52 || strings.ToLower(s) != s {
		t.Fatalf("String() = %q", s)
	}
	p, err := ParsePeerID(strings.ToUpper(s))
	if err != nil || p != id.ID {
		t.Fatalf("ParsePeerID: %v", err)
	}
	if _, err := ParsePeerID(s[:51]); err == nil {
		t.Fatal("short ID accepted")
	}
	fp := id.ID.Fingerprint()
	if !regexp.MustCompile(`^RLV-[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4}$`).MatchString(fp) {
		t.Fatalf("Fingerprint() = %q", fp)
	}
	if !strings.HasPrefix(s, NormalizeFingerprint(fp)) {
		t.Fatalf("fingerprint %s doesn't normalize to a prefix of %s", fp, s)
	}
	if got := NormalizeFingerprint("rlv-7QK4-m2xd"); got != "7qk4m2xd" {
		t.Fatalf("NormalizeFingerprint = %q", got)
	}
	if got := NormalizeFingerprint("not an id!"); got != "" {
		t.Fatalf("NormalizeFingerprint(garbage) = %q", got)
	}
}

func TestPeerKeyFromCertificate(t *testing.T) {
	id, _ := Generate()
	cert, err := id.TLSCertificate()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := PeerKey(cert.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(id.Public) {
		t.Fatal("PeerKey returned another key")
	}
	if _, err := PeerKey(nil); err == nil {
		t.Fatal("empty chain accepted")
	}
}

func TestCleanName(t *testing.T) {
	cases := map[string]string{
		"  Alice  ":             "Alice",
		"Al\u202eice":           "Alice", // right-to-left override
		"Bob\x00\x07":           "Bob",
		"a \t\n b":              "a b",
		strings.Repeat("x", 99): strings.Repeat("x", MaxNameLen),
		"\xff\xfeCarol":         "Carol",
		"Zoë 🦊":                 "Zoë 🦊",
	}
	for in, want := range cases {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFriendCodeRoundTrip(t *testing.T) {
	id, _ := Generate()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	addrs := []string{"203.0.113.5:47530", "[2001:db8::5]:47530", "MyHost.DDNS.net:47530"}
	code, err := id.FriendCode("Alice", addrs, now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, CodePrefix) || strings.ToLower(code) != code {
		t.Fatalf("code %q", code)
	}
	if len(code) > 300 {
		t.Errorf("code is %d characters, expected about 250 at most", len(code))
	}
	fc, err := ParseFriendCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if fc.ID != id.ID || fc.DisplayName != "Alice" || !fc.CreatedAt.Equal(now) {
		t.Fatalf("decoded %+v", fc)
	}
	want := []string{"203.0.113.5:47530", "[2001:db8::5]:47530", "myhost.ddns.net:47530"}
	if strings.Join(fc.Addresses, ",") != strings.Join(want, ",") {
		t.Fatalf("addresses %v", fc.Addresses)
	}
}

func TestFriendCodeAsPasted(t *testing.T) {
	id, _ := Generate()
	code, err := id.FriendCode("Bob", []string{"192.0.2.1:47530"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	body := code[len(CodePrefix):]
	wrapped := CodePrefix + body[:40] + "\r\n" + body[40:90] + "\n  " + body[90:]
	cases := map[string]string{
		"upper case":     strings.ToUpper(code),
		"wrapped":        wrapped,
		"in a sentence":  "Here's mine: " + code + ". Add me!",
		"trailing words": code + " thanks",
		"quoted":         `"` + code + `"`,
		"wrapped+words":  wrapped + "\ncheers, Bob",
	}
	for name, in := range cases {
		fc, err := ParseFriendCode(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if fc.ID != id.ID {
			t.Errorf("%s: wrong ID", name)
		}
	}
}

func TestFriendCodeRejectsDamage(t *testing.T) {
	id, _ := Generate()
	code, err := id.FriendCode("Carol", []string{"192.0.2.1:47530"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFriendCode("hello"); err != ErrNotFriendCode {
		t.Fatalf("plain text: %v", err)
	}
	if _, err := ParseFriendCode(code[:len(code)-5]); err == nil {
		t.Fatal("truncated code accepted")
	}
	// Every single-character substitution must be caught.
	const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"
	for i := len(CodePrefix); i < len(code); i++ {
		c := code[i]
		r := alphabet[(strings.IndexByte(alphabet, c)+7)%len(alphabet)]
		bad := code[:i] + string(r) + code[i+1:]
		if fc, err := ParseFriendCode(bad); err == nil && fc.ID == id.ID {
			// The last character may only carry padding bits.
			if i != len(code)-1 {
				t.Fatalf("substitution at %d accepted", i)
			}
		}
	}
}

func TestParseAddress(t *testing.T) {
	good := map[string]string{
		"1.2.3.4:1":              "1.2.3.4:1",
		"[::ffff:1.2.3.4]:47530": "1.2.3.4:47530",
		"[2001:DB8::1]:5":        "[2001:db8::1]:5",
		"example.com:47530":      "example.com:47530",
		" host-1.lan:9 ":         "host-1.lan:9",
	}
	for in, want := range good {
		a, err := ParseAddress(in)
		if err != nil {
			t.Errorf("ParseAddress(%q): %v", in, err)
			continue
		}
		if got, err := FormatAddress(a); err != nil || got != want {
			t.Errorf("round trip %q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"1.2.3.4", "1.2.3.4:0", "1.2.3.4:70000", "[fe80::1%eth0]:5",
		"-bad.com:5", "bad_host:5", "a..b:5", ":5"} {
		if _, err := ParseAddress(in); err == nil {
			t.Errorf("ParseAddress(%q) accepted", in)
		}
	}
}

func FuzzParseFriendCode(f *testing.F) {
	id, _ := Generate()
	code, _ := id.FriendCode("Fuzz", []string{"192.0.2.1:47530", "h.example:1"}, time.Now())
	f.Add(code)
	f.Add(CodePrefix)
	f.Add(CodePrefix + "zzzz")
	f.Add("relvia1:" + strings.Repeat("0", 300))
	f.Fuzz(func(t *testing.T, s string) {
		fc, err := ParseFriendCode(s)
		if err != nil {
			return
		}
		if len(fc.PublicKey) != 32 || len(fc.Addresses) > MaxAddresses {
			t.Fatalf("accepted invalid code: %+v", fc)
		}
		for _, a := range fc.Addresses {
			if _, err := ParseAddress(a); err != nil {
				t.Fatalf("accepted address %q that doesn't parse: %v", a, err)
			}
		}
		if CleanName(fc.DisplayName) != fc.DisplayName {
			t.Fatalf("name not clean: %q", fc.DisplayName)
		}
	})
}
