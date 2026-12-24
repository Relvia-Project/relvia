// SPDX-License-Identifier: GPL-3.0-or-later

// Package identity manages the node's permanent Ed25519 identity, peer IDs
// and fingerprints, the TLS certificates that carry the key on peer
// connections, and friend codes.
package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zeebo/blake3"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/secretfile"
)

// encoding is lowercase Crockford base32 (no I, L, O, U), used for peer IDs,
// fingerprints and friend codes.
var encoding = base32.NewEncoding("0123456789abcdefghjkmnpqrstvwxyz").WithPadding(base32.NoPadding)

// normalizeBase32 maps the characters people confuse onto the alphabet and
// drops separators, as Crockford's spec suggests.
func normalizeBase32(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch {
		case r == 'i' || r == 'l':
			b.WriteByte('1')
		case r == 'o':
			b.WriteByte('0')
		case r == '-' || unicode.IsSpace(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// PeerID is BLAKE3(public key): a node's stable identifier.
type PeerID [32]byte

// IDFromKey derives the peer ID of a public key.
func IDFromKey(pub ed25519.PublicKey) PeerID {
	return PeerID(blake3.Sum256(pub))
}

// String is the full ID in lowercase base32 (52 characters), used in the
// control API.
func (p PeerID) String() string { return encoding.EncodeToString(p[:]) }

// Fingerprint is the short form people compare out of band, e.g.
// RLV-7QK4-M2XD-9HFA: the first 60 bits of the ID.
func (p PeerID) Fingerprint() string {
	s := strings.ToUpper(encoding.EncodeToString(p[:])[:12])
	return "RLV-" + s[0:4] + "-" + s[4:8] + "-" + s[8:12]
}

// Compare orders peer IDs bytewise; the higher ID wins duplicate-connection
// races.
func (p PeerID) Compare(q PeerID) int { return bytes.Compare(p[:], q[:]) }

// ParsePeerID parses the String form.
func ParsePeerID(s string) (PeerID, error) {
	var p PeerID
	raw, err := encoding.DecodeString(normalizeBase32(s))
	if err != nil || len(raw) != len(p) {
		return p, errors.New("invalid peer ID")
	}
	copy(p[:], raw)
	return p, nil
}

// PeerIDFromBytes converts a raw ID, as sent on the wire.
func PeerIDFromBytes(b []byte) (PeerID, error) {
	var p PeerID
	if len(b) != len(p) {
		return p, errors.New("invalid peer ID")
	}
	copy(p[:], b)
	return p, nil
}

// NormalizeFingerprint reduces a full ID, a fingerprint or a prefix of
// either to bare lowercase base32 for prefix matching ("RLV-7QK4-M2" ->
// "7qk4m2"). It returns "" if s can't be part of an ID.
func NormalizeFingerprint(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 4 && strings.EqualFold(s[:4], "rlv-") {
		s = s[4:]
	}
	s = normalizeBase32(s)
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefghjkmnpqrstvwxyz", r) {
			return ""
		}
	}
	return s
}

// Identity is the node's keypair.
type Identity struct {
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
	ID      PeerID
}

// New wraps a private key.
func New(priv ed25519.PrivateKey) *Identity {
	pub := priv.Public().(ed25519.PublicKey)
	return &Identity{Private: priv, Public: pub, ID: IDFromKey(pub)}
}

// Generate creates a fresh identity (tests; LoadOrCreate for real use).
func Generate() (*Identity, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return New(priv), nil
}

// LoadOrCreate loads the identity key from path (PKCS#8 PEM), generating
// and saving a new one if the file doesn't exist. The file is the node's
// identity: losing it means every friend has to add the node again.
func LoadOrCreate(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		id, err := Generate()
		if err != nil {
			return nil, err
		}
		if err := SaveKey(path, id.Private); err != nil {
			return nil, err
		}
		return id, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read identity key: %w", err)
	}
	// Saved by a version that didn't restrict it (on Windows): best effort.
	_ = secretfile.Restrict(path)
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("identity key %s: not a PEM private key", path)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("identity key %s: %w", path, err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("identity key %s: not an Ed25519 key", path)
	}
	return New(priv), nil
}

// SaveKey writes an identity key file (PKCS#8 PEM, owner-only), replacing
// any file there.
func SaveKey(path string, priv ed25519.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}
	if err := secretfile.Write(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
		return fmt.Errorf("save identity key: %w", err)
	}
	return nil
}

// TLSCertificate makes a self-signed certificate for the identity key.
// Peers pin the key, not the certificate, so a fresh one per run is fine.
func (id *Identity) TLSCertificate() (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "relvia"},
		NotBefore:    now.Add(-24 * time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, id.Public, id.Private)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: id.Private}, nil
}

// PeerKey extracts the Ed25519 identity key from a peer's TLS certificate
// chain. Only the leaf matters: there are no CAs.
func PeerKey(rawCerts [][]byte) (ed25519.PublicKey, error) {
	if len(rawCerts) == 0 {
		return nil, errors.New("peer sent no certificate")
	}
	cert, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return nil, fmt.Errorf("peer certificate: %w", err)
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("peer certificate is not an Ed25519 key")
	}
	// TLS proves possession of the key; the certificate's other fields
	// (names, dates) mean nothing here.
	return pub, nil
}

// MaxNameLen is the longest display name or nickname, in characters.
const MaxNameLen = 64

// CleanName trims a display name, drops control and formatting characters
// (which could disguise one name as another) and limits its length.
func CleanName(s string) string { return cleanText(s, MaxNameLen) }

// MaxTextLen is the longest note or message sent along with a friend
// request or suggestion, in characters.
const MaxTextLen = 300

// CleanText is CleanName for such a text. It becomes a single line.
func CleanText(s string) string { return cleanText(s, MaxTextLen) }

func cleanText(s string, maxLen int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	n := 0
	space := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsSpace(r) {
			// Collapse runs of whitespace into one space.
			if space {
				continue
			}
			space, r = true, ' '
		} else {
			space = false
		}
		if n == maxLen {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
