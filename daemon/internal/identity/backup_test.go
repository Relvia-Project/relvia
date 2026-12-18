// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func testBackup(t testing.TB) *Backup {
	id, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	friend, _ := Generate()
	foe, _ := Generate()
	return &Backup{Key: id.Private, Name: "Alice", CreatedAt: time.Now().Truncate(time.Second),
		Friends: []BackupFriend{{PublicKey: friend.Public, Name: "Bob", Nickname: "Bobby",
			Addresses: []string{"192.0.2.1:47530"}, UploadLimit: 1 << 20}},
		Blocked: []BackupPeer{{PublicKey: foe.Public, Name: "Mallory"}}}
}

func TestBackupRoundTrip(t *testing.T) {
	b := testBackup(t)
	for _, pass := range []string{"", "correct horse battery staple"} {
		data, err := b.Encode(pass)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte(b.ID().Fingerprint())) {
			t.Error("no fingerprint in the file")
		}
		if BackupEncrypted(data) != (pass != "") {
			t.Errorf("encrypted %v with passphrase %q", BackupEncrypted(data), pass)
		}
		if pass != "" && bytes.Contains(data, []byte("Bobby")) {
			t.Error("encrypted backup shows its content")
		}
		got, err := DecodeBackup(data, pass)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Key.Equal(b.Key) || got.Name != "Alice" || !got.CreatedAt.Equal(b.CreatedAt) ||
			len(got.Friends) != 1 || got.Friends[0].Nickname != "Bobby" || got.Friends[0].UploadLimit != 1<<20 ||
			len(got.Blocked) != 1 || got.Blocked[0].Name != "Mallory" {
			t.Fatalf("got %+v", got)
		}
		if pass != "" {
			if _, err := DecodeBackup(data, ""); !errors.Is(err, ErrNeedPassphrase) {
				t.Errorf("no passphrase: %v", err)
			}
			if _, err := DecodeBackup(data, "wrong"); !errors.Is(err, ErrPassphrase) {
				t.Errorf("wrong passphrase: %v", err)
			}
		}
	}
	if _, err := DecodeBackup([]byte("hello"), ""); err == nil {
		t.Error("garbage accepted")
	}
	// Tampering with an encrypted backup's parameters is refused, not
	// obeyed.
	data, _ := b.Encode("x")
	huge := strings.Replace(string(data), "m=65536", "m=99999999", 1)
	if _, err := DecodeBackup([]byte(huge), "x"); err == nil || errors.Is(err, ErrPassphrase) {
		t.Errorf("huge memory: %v", err)
	}
}

func FuzzDecodeBackup(f *testing.F) {
	b := testBackup(f)
	plain, _ := b.Encode("")
	f.Add(plain)
	f.Add([]byte("-----BEGIN RELVIA IDENTITY-----\nEncryption: argon2id-xchacha20poly1305\nArgon2: t=1,m=8,p=1\n\nAAAA\n-----END RELVIA IDENTITY-----\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		// Encrypted inputs are skipped: the KDF is slow on purpose.
		if BackupEncrypted(data) {
			return
		}
		got, err := DecodeBackup(data, "")
		if err != nil {
			return
		}
		if len(got.Key) != 64 {
			t.Fatal("bad key accepted")
		}
		for _, fr := range got.Friends {
			if len(fr.PublicKey) != 32 {
				t.Fatal("bad friend key accepted")
			}
		}
	})
}
