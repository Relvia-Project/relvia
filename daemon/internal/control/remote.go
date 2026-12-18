// SPDX-License-Identifier: GPL-3.0-or-later

package control

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
)

// ListenTLS listens for remote control connections on addr. Clients
// authenticate the daemon by pinning its certificate fingerprint;
// controllers authenticate at the JSON-RPC level (pairing / login), so no
// client certificate is requested.
func ListenTLS(addr string, cert tls.Certificate) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	return tls.NewListener(l, &tls.Config{
		Certificates: []tls.Certificate{cert},
		// TLS 1.2 is allowed for Windows 10's Schannel; Go only offers
		// AEAD/ECDHE suites for it.
		MinVersion: tls.VersionTLS12,
	}), nil
}

// ErrFingerprintMismatch means the daemon presented an unexpected certificate.
var ErrFingerprintMismatch = errors.New("daemon certificate does not match the pinned fingerprint")

// DialTLS connects to a remote daemon. If pin is non-nil, the daemon's
// certificate must have that SHA-256 fingerprint. If pin is nil (pairing),
// any certificate is accepted and its fingerprint returned for the pairing
// proof.
func DialTLS(ctx context.Context, addr string, pin []byte) (*Client, []byte, error) {
	var seen []byte
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Verification is done by fingerprint below, not by CA chains.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("daemon sent no certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			seen = sum[:]
			if pin != nil && subtle.ConstantTimeCompare(seen, pin) != 1 {
				return ErrFingerprintMismatch
			}
			return nil
		},
	}
	d := tls.Dialer{Config: cfg}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	return NewClient(conn), seen, nil
}
