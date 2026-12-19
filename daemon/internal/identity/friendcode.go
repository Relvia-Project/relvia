// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	// CodePrefix starts every friend code; the digit is the format version.
	CodePrefix = "relvia1:"

	codeVersion  = 1
	codeSigLabel = "relvia-friendcode-v1\x00"

	// MaxAddresses limits the addresses in a friend code or Hello.
	MaxAddresses = 16
	// maxCodeLen bounds the input accepted by ParseFriendCode.
	maxCodeLen = 4096
	maxHostLen = 253
)

// FriendCode is a decoded, signature-checked friend code.
type FriendCode struct {
	PublicKey   ed25519.PublicKey
	ID          PeerID
	DisplayName string
	Addresses   []string // host:port
	CreatedAt   time.Time
}

// FriendCode builds the signed code for this identity.
func (id *Identity) FriendCode(name string, addrs []string, now time.Time) (string, error) {
	body := &pb.FriendCodeBody{
		Version:     codeVersion,
		PublicKey:   id.Public,
		DisplayName: CleanName(name),
		CreatedAt:   now.Unix(),
	}
	for _, a := range addrs {
		pa, err := ParseAddress(a)
		if err != nil {
			return "", err
		}
		if len(body.Addresses) == MaxAddresses {
			break
		}
		body.Addresses = append(body.Addresses, pa)
	}
	raw, err := proto.Marshal(body)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(id.Private, append([]byte(codeSigLabel), raw...))
	out, err := proto.Marshal(&pb.FriendCode{Body: raw, Signature: sig})
	if err != nil {
		return "", err
	}
	return CodePrefix + encoding.EncodeToString(out), nil
}

// ErrNotFriendCode means the text isn't a Relvia friend code at all, as
// opposed to a damaged one.
var ErrNotFriendCode = errors.New("not a Relvia friend code (it should start with " + CodePrefix + ")")

// ParseFriendCode decodes and verifies a friend code. Whitespace (e.g. line
// breaks added by chat apps) and surrounding text up to the prefix are
// ignored.
func ParseFriendCode(s string) (*FriendCode, error) {
	if len(s) > maxCodeLen {
		return nil, errors.New("friend code is too long")
	}
	i := indexASCIIFold(s, CodePrefix)
	if i < 0 {
		return nil, ErrNotFriendCode
	}
	s = s[i+len(CodePrefix):]
	// Chat apps may wrap a long code over several lines, and people paste
	// it with words after it. Collect the whitespace-separated runs of code
	// characters (stopping at anything else, such as a full stop) and try
	// the longest join first.
	var parts []string
	for _, f := range strings.Fields(s) {
		end := strings.IndexFunc(f, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		})
		if end >= 0 {
			f = f[:end]
		}
		if f != "" {
			parts = append(parts, f)
		}
		if end >= 0 {
			break
		}
	}
	if len(parts) == 0 {
		return nil, errDamaged
	}
	var firstErr error
	for n := len(parts); n > 0; n-- {
		code, err := decodeCode(strings.Join(parts[:n], ""))
		if err == nil {
			return code, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

// indexASCIIFold finds prefix (ASCII) in s ignoring case. Lowering all of s
// first would shift byte offsets when it contains other scripts.
func indexASCIIFold(s, prefix string) int {
	for i := 0; i+len(prefix) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(prefix)], prefix) {
			return i
		}
	}
	return -1
}

var errDamaged = errors.New("friend code is damaged or incomplete")

func decodeCode(s string) (*FriendCode, error) {
	raw, err := encoding.DecodeString(normalizeBase32(s))
	if err != nil {
		return nil, errDamaged
	}
	var fc pb.FriendCode
	if err := proto.Unmarshal(raw, &fc); err != nil {
		return nil, errDamaged
	}
	var body pb.FriendCodeBody
	if err := proto.Unmarshal(fc.Body, &body); err != nil {
		return nil, errDamaged
	}
	if body.Version != codeVersion {
		return nil, fmt.Errorf("friend code version %d is not supported; update Relvia", body.Version)
	}
	if len(body.PublicKey) != ed25519.PublicKeySize {
		return nil, errDamaged
	}
	pub := ed25519.PublicKey(body.PublicKey)
	if len(fc.Signature) != ed25519.SignatureSize ||
		!ed25519.Verify(pub, append([]byte(codeSigLabel), fc.Body...), fc.Signature) {
		return nil, errors.New("friend code is damaged or incomplete (signature check failed)")
	}
	out := &FriendCode{
		PublicKey:   pub,
		ID:          IDFromKey(pub),
		DisplayName: CleanName(body.DisplayName),
		CreatedAt:   time.Unix(body.CreatedAt, 0).UTC(),
	}
	// The signature proves these came from the key holder, but they're
	// still only hints: skip anything malformed rather than reject the code.
	out.Addresses = AddressesFromProto(body.Addresses)
	return out, nil
}

// ParseAddress validates "host:port" (IPv4, [IPv6] or a DNS name) and
// converts it to its wire form.
func ParseAddress(s string) (*pb.Address, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("address %q: %w", s, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("address %q: invalid port", s)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return nil, fmt.Errorf("address %q: scoped (link-local) addresses can't be shared", s)
		}
		return &pb.Address{Ip: ip.Unmap().AsSlice(), Port: uint32(port)}, nil
	}
	if !validHost(host) {
		return nil, fmt.Errorf("address %q: invalid host name", s)
	}
	return &pb.Address{Host: strings.ToLower(host), Port: uint32(port)}, nil
}

// FormatAddress is the inverse of ParseAddress.
func FormatAddress(a *pb.Address) (string, error) {
	if a == nil || a.Port == 0 || a.Port > 65535 {
		return "", errors.New("invalid port")
	}
	port := strconv.FormatUint(uint64(a.Port), 10)
	switch {
	case len(a.Ip) > 0 && a.Host != "":
		return "", errors.New("address has both IP and host")
	case len(a.Ip) > 0:
		ip, ok := netip.AddrFromSlice(a.Ip)
		if !ok {
			return "", errors.New("invalid IP")
		}
		return netip.AddrPortFrom(ip.Unmap(), uint16(a.Port)).String(), nil
	case validHost(a.Host):
		return net.JoinHostPort(a.Host, port), nil
	}
	return "", errors.New("invalid host name")
}

// AddressesFromProto converts wire addresses, dropping invalid ones and
// duplicates and keeping at most MaxAddresses.
func AddressesFromProto(in []*pb.Address) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, a := range in {
		s, err := FormatAddress(a)
		if err != nil || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) == MaxAddresses {
			break
		}
	}
	return out
}

// AddressesToProto converts host:port strings, skipping invalid ones.
func AddressesToProto(in []string) []*pb.Address {
	var out []*pb.Address
	for _, s := range in {
		if a, err := ParseAddress(s); err == nil && len(out) < MaxAddresses {
			out = append(out, a)
		}
	}
	return out
}

// validHost accepts DNS names made of letters, digits, hyphens and dots.
func validHost(h string) bool {
	if h == "" || len(h) > maxHostLen {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}
