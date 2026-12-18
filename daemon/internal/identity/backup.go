// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// A backup holds what moving to another machine needs: the identity key,
// the display name, the friends and the blocked keys. Shares and downloads
// belong to the machine and aren't in it.
//
// It is a PEM block of JSON, optionally encrypted with a passphrase:
// Argon2id derives a key for XChaCha20-Poly1305, and the block's body is
// salt ‖ nonce ‖ ciphertext.

const (
	backupPEMType    = "RELVIA IDENTITY"
	backupVersion    = 1
	backupEncryption = "argon2id-xchacha20poly1305"
	saltSize         = 16
	// Argon2id parameters for new backups (RFC 9106's second recommended
	// option, with 64 MiB so small NAS boxes cope).
	argonTime    = 3
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 4
	// maxArgonMemory bounds what a backup may ask for (1 GiB).
	maxArgonMemory = 1024 * 1024
)

// ErrPassphrase means a backup is encrypted and the passphrase is missing
// or wrong.
var ErrPassphrase = errors.New("wrong passphrase")

// ErrNeedPassphrase means a backup is encrypted and no passphrase was
// given.
var ErrNeedPassphrase = errors.New("this backup is protected by a passphrase")

// Backup is the content of an identity backup.
type Backup struct {
	Key       ed25519.PrivateKey
	Name      string
	Friends   []BackupFriend
	Blocked   []BackupPeer
	CreatedAt time.Time
}

// BackupFriend is a friend in a backup.
type BackupFriend struct {
	PublicKey     []byte   `json:"publicKey"`
	Name          string   `json:"name,omitempty"`
	Nickname      string   `json:"nickname,omitempty"`
	Addresses     []string `json:"addresses,omitempty"`
	UploadLimit   int64    `json:"uploadLimit,omitempty"`
	DownloadLimit int64    `json:"downloadLimit,omitempty"`
}

// BackupPeer is a blocked key in a backup.
type BackupPeer struct {
	PublicKey []byte `json:"publicKey"`
	Name      string `json:"name,omitempty"`
}

type backupJSON struct {
	Version   int            `json:"version"`
	Seed      []byte         `json:"seed"` // the Ed25519 private key's seed
	Name      string         `json:"name,omitempty"`
	Friends   []BackupFriend `json:"friends,omitempty"`
	Blocked   []BackupPeer   `json:"blocked,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
}

// ID is the backed-up identity's peer ID.
func (b *Backup) ID() PeerID { return IDFromKey(b.Key.Public().(ed25519.PublicKey)) }

// Encode writes the backup, encrypted if passphrase isn't empty.
func (b *Backup) Encode(passphrase string) ([]byte, error) {
	if len(b.Key) != ed25519.PrivateKeySize {
		return nil, errors.New("backup: no key")
	}
	plain, err := json.Marshal(backupJSON{Version: backupVersion, Seed: b.Key.Seed(), Name: b.Name,
		Friends: b.Friends, Blocked: b.Blocked, CreatedAt: b.CreatedAt.UTC()})
	if err != nil {
		return nil, err
	}
	block := &pem.Block{Type: backupPEMType, Headers: map[string]string{
		"Fingerprint": b.ID().Fingerprint(),
	}, Bytes: plain}
	if passphrase != "" {
		salt := make([]byte, saltSize)
		nonce := make([]byte, chacha20poly1305.NonceSizeX)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		params := argonParams{argonTime, argonMemory, argonThreads}
		aead, err := chacha20poly1305.NewX(params.key(passphrase, salt))
		if err != nil {
			return nil, err
		}
		block.Headers["Encryption"] = backupEncryption
		block.Headers["Argon2"] = params.String()
		body := append(append(salt, nonce...), aead.Seal(nil, nonce, plain, []byte(backupPEMType))...)
		block.Bytes = body
	}
	head := "Relvia identity backup. Whoever has this file can act as you towards your friends:\n" +
		"keep it private. Restore it with Settings > General > Import Identity, or relvia\n" +
		"identity import.\n\n"
	return append([]byte(head), pem.EncodeToMemory(block)...), nil
}

// BackupEncrypted reports whether data is a passphrase-protected backup.
func BackupEncrypted(data []byte) bool {
	block, _ := pem.Decode(data)
	return block != nil && block.Headers["Encryption"] != ""
}

// DecodeBackup reads a backup. An encrypted one needs its passphrase:
// ErrNeedPassphrase if none is given, ErrPassphrase if it's wrong.
func DecodeBackup(data []byte, passphrase string) (*Backup, error) {
	var block *pem.Block
	for rest := data; ; {
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("not a Relvia identity backup")
		}
		if block.Type == backupPEMType {
			break
		}
	}
	plain := block.Bytes
	switch enc := block.Headers["Encryption"]; enc {
	case "":
	case backupEncryption:
		if passphrase == "" {
			return nil, ErrNeedPassphrase
		}
		params, err := parseArgonParams(block.Headers["Argon2"])
		if err != nil {
			return nil, err
		}
		if len(plain) < saltSize+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead {
			return nil, errors.New("backup: damaged")
		}
		salt, nonce, ct := plain[:saltSize], plain[saltSize:saltSize+chacha20poly1305.NonceSizeX],
			plain[saltSize+chacha20poly1305.NonceSizeX:]
		aead, err := chacha20poly1305.NewX(params.key(passphrase, salt))
		if err != nil {
			return nil, err
		}
		if plain, err = aead.Open(nil, nonce, ct, []byte(backupPEMType)); err != nil {
			return nil, ErrPassphrase
		}
	default:
		return nil, fmt.Errorf("backup: unknown encryption %q", enc)
	}
	var j backupJSON
	if err := json.Unmarshal(plain, &j); err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	if j.Version != backupVersion {
		return nil, fmt.Errorf("backup: version %d isn't supported (made by a newer Relvia?)", j.Version)
	}
	if len(j.Seed) != ed25519.SeedSize {
		return nil, errors.New("backup: no valid key")
	}
	b := &Backup{Key: ed25519.NewKeyFromSeed(j.Seed), Name: CleanName(j.Name), CreatedAt: j.CreatedAt}
	for _, f := range j.Friends {
		if len(f.PublicKey) == ed25519.PublicKeySize {
			f.Name, f.Nickname = CleanName(f.Name), CleanName(f.Nickname)
			b.Friends = append(b.Friends, f)
		}
	}
	for _, p := range j.Blocked {
		if len(p.PublicKey) == ed25519.PublicKeySize {
			p.Name = CleanName(p.Name)
			b.Blocked = append(b.Blocked, p)
		}
	}
	return b, nil
}

type argonParams struct {
	time, memory uint32
	threads      uint8
}

func (p argonParams) String() string {
	return fmt.Sprintf("t=%d,m=%d,p=%d", p.time, p.memory, p.threads)
}

func (p argonParams) key(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, p.time, p.memory, p.threads, chacha20poly1305.KeySize)
}

func parseArgonParams(s string) (argonParams, error) {
	var p argonParams
	bad := fmt.Errorf("backup: bad Argon2 parameters %q", s)
	for kv := range strings.SplitSeq(s, ",") {
		k, v, ok := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(v, 10, 32)
		if !ok || err != nil || n == 0 {
			return p, bad
		}
		switch k {
		case "t":
			p.time = uint32(n)
		case "m":
			p.memory = uint32(n)
		case "p":
			if n > 255 {
				return p, bad
			}
			p.threads = uint8(n)
		default:
			return p, bad
		}
	}
	if p.time == 0 || p.time > 100 || p.memory < 8*uint32(p.threads) || p.memory > maxArgonMemory || p.threads == 0 {
		return p, bad
	}
	return p, nil
}
