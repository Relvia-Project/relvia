// SPDX-License-Identifier: GPL-3.0-or-later

// Package stun encodes STUN Binding requests and decodes their answers
// (RFC 5389 / 8489), just enough to learn the address a server sees a UDP
// socket at. The requests carry no attributes, so nothing but the socket's
// address is revealed. Sending and receiving is left to the caller, which
// shares the socket with QUIC.
package stun

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
)

// Message types and attributes used here.
const (
	typeBindingRequest  = 0x0001
	typeBindingSuccess  = 0x0101
	typeBindingError    = 0x0111
	attrMappedAddress   = 0x0001
	attrErrorCode       = 0x0009
	attrXORMappedAddr   = 0x0020
	attrXORMappedAddrV0 = 0x8020 // pre-RFC servers
	magicCookie         = 0x2112A442
	headerLen           = 20
)

// TxID identifies a request; the answer carries the same one.
type TxID [12]byte

// NewRequest returns a Binding request with a fresh transaction ID.
func NewRequest() (TxID, []byte) {
	var id TxID
	rand.Read(id[:])
	b := make([]byte, headerLen)
	binary.BigEndian.PutUint16(b[0:], typeBindingRequest)
	binary.BigEndian.PutUint32(b[4:], magicCookie)
	copy(b[8:], id[:])
	return id, b
}

// IsMessage says whether a packet looks like STUN: the two top bits clear
// (which also sets it apart from QUIC), the magic cookie, and a length
// that fits.
func IsMessage(b []byte) bool {
	return len(b) >= headerLen && b[0]&0xC0 == 0 &&
		binary.BigEndian.Uint32(b[4:]) == magicCookie &&
		int(binary.BigEndian.Uint16(b[2:]))+headerLen <= len(b)
}

// Transaction returns a message's transaction ID (call IsMessage first).
func Transaction(b []byte) TxID {
	var id TxID
	copy(id[:], b[8:20])
	return id
}

// ErrNoAddress means a success answer without a mapped address.
var ErrNoAddress = errors.New("the STUN answer has no address")

// ParseResponse decodes the answer to a Binding request: the address the
// server saw us at, or the server's error.
func ParseResponse(b []byte) (netip.AddrPort, error) {
	if !IsMessage(b) {
		return netip.AddrPort{}, errors.New("not a STUN message")
	}
	typ := binary.BigEndian.Uint16(b[0:])
	attrs := b[headerLen : headerLen+int(binary.BigEndian.Uint16(b[2:]))]
	var mapped, xored netip.AddrPort
	var errCode int
	var errText string
	for len(attrs) >= 4 {
		at, n := binary.BigEndian.Uint16(attrs[0:]), int(binary.BigEndian.Uint16(attrs[2:]))
		if 4+n > len(attrs) {
			return netip.AddrPort{}, errors.New("truncated STUN attribute")
		}
		v := attrs[4 : 4+n]
		switch at {
		case attrMappedAddress:
			mapped, _ = parseAddress(v, nil)
		case attrXORMappedAddr, attrXORMappedAddrV0:
			if a, ok := parseAddress(v, b[4:20]); ok && !xored.IsValid() {
				xored = a
			}
		case attrErrorCode:
			if n >= 4 {
				errCode = int(v[2]&7)*100 + int(v[3])
				errText = string(v[4:])
			}
		}
		attrs = attrs[min(len(attrs), 4+(n+3)&^3):] // padded to 4 bytes
	}
	switch typ {
	case typeBindingSuccess:
	case typeBindingError:
		return netip.AddrPort{}, fmt.Errorf("STUN error %d %s", errCode, errText)
	default:
		return netip.AddrPort{}, fmt.Errorf("unexpected STUN message type %#04x", typ)
	}
	if xored.IsValid() {
		return xored, nil
	}
	if mapped.IsValid() {
		return mapped, nil
	}
	return netip.AddrPort{}, ErrNoAddress
}

// parseAddress decodes a (XOR-)MAPPED-ADDRESS value; key is the cookie and
// transaction ID for the XOR form, nil for the plain one.
func parseAddress(v, key []byte) (netip.AddrPort, bool) {
	if len(v) < 4 {
		return netip.AddrPort{}, false
	}
	port := binary.BigEndian.Uint16(v[2:])
	ip := v[4:]
	switch {
	case v[1] == 1 && len(ip) >= 4:
		ip = ip[:4]
	case v[1] == 2 && len(ip) >= 16:
		ip = ip[:16]
	default:
		return netip.AddrPort{}, false
	}
	ip = append([]byte(nil), ip...)
	if key != nil {
		port ^= magicCookie >> 16
		for i := range ip {
			ip[i] ^= key[i]
		}
	}
	a, _ := netip.AddrFromSlice(ip)
	return netip.AddrPortFrom(a, port), true
}

// Response builds a Binding success answer reporting addr (servers and
// tests).
func Response(id TxID, addr netip.AddrPort) []byte {
	ip := addr.Addr().Unmap()
	raw := ip.AsSlice()
	family := byte(1)
	if ip.Is6() {
		family = 2
	}
	val := make([]byte, 4+len(raw))
	val[1] = family
	binary.BigEndian.PutUint16(val[2:], addr.Port()^magicCookie>>16)
	b := make([]byte, headerLen, headerLen+4+len(val))
	binary.BigEndian.PutUint16(b[0:], typeBindingSuccess)
	binary.BigEndian.PutUint16(b[2:], uint16(4+len(val)))
	binary.BigEndian.PutUint32(b[4:], magicCookie)
	copy(b[8:], id[:])
	for i := range raw {
		val[4+i] = raw[i] ^ b[4+i]
	}
	b = binary.BigEndian.AppendUint16(b, attrXORMappedAddr)
	b = binary.BigEndian.AppendUint16(b, uint16(len(val)))
	return append(b, val...)
}

// IsRequest says whether a packet is a Binding request.
func IsRequest(b []byte) bool {
	return IsMessage(b) && binary.BigEndian.Uint16(b[0:]) == typeBindingRequest
}
