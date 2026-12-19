// SPDX-License-Identifier: GPL-3.0-or-later

// Package remote implements remote control of the daemon: the TLS control
// listener, pairing of GUIs ("controllers") and their authentication.
//
// Pairing: the daemon creates a one-time code (60 bits, 10 minutes). The GUI
// connects over TLS, notes the daemon certificate's SHA-256 fingerprint F,
// and sends HMAC(code, "controller" || F). The daemon checks it against its
// own fingerprint, so a man-in-the-middle (who must present a different
// certificate) can't relay the proof. The daemon answers with
// HMAC(code, "daemon" || F), proving to the GUI it knows the code too, plus a
// random 256-bit controller token. The GUI pins F and from then on sends the
// token only after verifying the pinned certificate.
package remote

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// CodeTTL is how long a pairing code stays valid.
	CodeTTL = 10 * time.Minute
	// MaxPairingFailures invalidates all codes after this many bad proofs,
	// so an attacker can't keep guessing against a code's lifetime.
	MaxPairingFailures = 5

	codeLen      = 12 // 12 × 5 bits = 60 bits
	codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

	controllerLabel = "relvia-pair-v1/controller\x00"
	daemonLabel     = "relvia-pair-v1/daemon\x00"
)

// NewCode returns a random code formatted as XXXX-XXXX-XXXX (Crockford
// base32, no ambiguous letters).
func NewCode() string {
	buf := make([]byte, codeLen)
	if _, err := rand.Read(buf); err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	var b strings.Builder
	for i, v := range buf {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(codeAlphabet[v&31]) // 256 is a multiple of 32: no bias
	}
	return b.String()
}

// NormalizeCode canonicalizes user input: drops separators and spaces,
// upper-cases, and maps the look-alikes I/L→1 and O→0. It returns false if
// the result isn't a well-formed code. The GUI implements the same rules.
func NormalizeCode(s string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch r {
		case '-', ' ', '\t':
			continue
		case 'I', 'L':
			r = '1'
		case 'O':
			r = '0'
		}
		if !strings.ContainsRune(codeAlphabet, r) {
			return "", false
		}
		b.WriteRune(r)
	}
	if b.Len() != codeLen {
		return "", false
	}
	return b.String(), true
}

func proof(label, code string, fingerprint []byte) []byte {
	mac := hmac.New(sha256.New, []byte(code))
	mac.Write([]byte(label))
	mac.Write(fingerprint)
	return mac.Sum(nil)
}

// ControllerProof is what the GUI sends; code must be normalized.
func ControllerProof(code string, fingerprint []byte) []byte {
	return proof(controllerLabel, code, fingerprint)
}

// DaemonProof is what the daemon answers; code must be normalized.
func DaemonProof(code string, fingerprint []byte) []byte {
	return proof(daemonLabel, code, fingerprint)
}

// Codes holds the active pairing codes.
type Codes struct {
	mu       sync.Mutex
	codes    map[string]time.Time // normalized code → expiry
	failures int
	// failedFrom counts the failures by source address, for the log.
	failedFrom map[string]int
	now        func() time.Time
}

// FailedSource is an address that sent wrong pairing proofs, and how many.
type FailedSource struct {
	Addr     string
	Attempts int
}

// NewCodes returns an empty code set.
func NewCodes() *Codes {
	return &Codes{codes: make(map[string]time.Time), failedFrom: make(map[string]int), now: time.Now}
}

// Create adds a new code and returns it (formatted) with its expiry.
func (c *Codes) Create() (string, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	code := NewCode()
	norm, _ := NormalizeCode(code)
	exp := c.now().Add(CodeTTL)
	c.codes[norm] = exp
	c.failures = 0
	clear(c.failedFrom)
	return code, exp
}

// Active returns how many unexpired codes exist.
func (c *Codes) Active() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	return len(c.codes)
}

// Redeem checks a controller proof, sent from the address from, against
// every active code. On success the matching code is consumed and returned.
// On failure the failure count rises; at MaxPairingFailures all codes are
// revoked, and revokedBy lists where the counted failures came from, most
// first (it's nil unless that just happened).
func (c *Codes) Redeem(controllerProof, fingerprint []byte, from string) (code string, ok bool, revokedBy []FailedSource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	for norm := range c.codes {
		if subtle.ConstantTimeCompare(ControllerProof(norm, fingerprint), controllerProof) == 1 {
			delete(c.codes, norm)
			return norm, true, nil
		}
	}
	c.failures++
	c.failedFrom[from]++
	if c.failures >= MaxPairingFailures && len(c.codes) > 0 {
		for addr, n := range c.failedFrom {
			revokedBy = append(revokedBy, FailedSource{Addr: addr, Attempts: n})
		}
		slices.SortFunc(revokedBy, func(a, b FailedSource) int {
			return cmp.Or(cmp.Compare(b.Attempts, a.Attempts), cmp.Compare(a.Addr, b.Addr))
		})
		clear(c.codes)
		c.failures = 0
		clear(c.failedFrom)
		return "", false, revokedBy
	}
	return "", false, nil
}

func (c *Codes) pruneLocked() {
	now := c.now()
	for k, exp := range c.codes {
		if !now.Before(exp) {
			delete(c.codes, k)
		}
	}
}

// NewToken returns a random controller token and its SHA-256 hash (which is
// all the daemon stores).
func NewToken() (token string, hash []byte) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	token = base64.RawURLEncoding.EncodeToString(buf)
	return token, HashToken(token)
}

// HashToken hashes a controller token for storage and comparison.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// NewControllerID returns a random identifier for a paired controller.
func NewControllerID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}
