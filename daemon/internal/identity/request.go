// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"crypto/ed25519"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"

	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	requestVersion  = 1
	requestSigLabel = "relvia-request-v1\x00"
	// maxRequestLen bounds a serialized SignedRequest: a key, a name, up to
	// MaxAddresses addresses (a DNS name each, at worst), a message and a
	// signature.
	maxRequestLen = 8192
)

// SignedRequest is a friend request signed by the requester, for a mutual
// friend to pass on (see SignedRequest in peer.proto). The signature
// proves the key holder asked to befriend Target at SignedAt; the name and
// addresses are the requester's own claims, as in a friend code.
type SignedRequest struct {
	PublicKey   ed25519.PublicKey
	ID          PeerID
	DisplayName string
	Addresses   []string // host:port
	Target      PeerID
	SignedAt    time.Time
	Message     string // from the requester, "" if none
}

// SignRequest builds our signed request to befriend target, with an
// optional message to them.
func (id *Identity) SignRequest(name string, addrs []string, target PeerID, message string, now time.Time) (*pb.SignedRequest, error) {
	body := &pb.SignedRequestBody{
		Version:     requestVersion,
		PublicKey:   id.Public,
		DisplayName: CleanName(name),
		Addresses:   AddressesToProto(addrs),
		Target:      target[:],
		SignedAt:    now.Unix(),
		Message:     CleanText(message),
	}
	raw, err := proto.Marshal(body)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(id.Private, append([]byte(requestSigLabel), raw...))
	return &pb.SignedRequest{Body: raw, Signature: sig}, nil
}

var errBadRequest = errors.New("invalid signed friend request")

// ParseSignedRequest checks a signed request and decodes it. It checks
// only the signature and form: whether the target, time and key are
// acceptable is the caller's decision.
func ParseSignedRequest(r *pb.SignedRequest) (*SignedRequest, error) {
	if r == nil || len(r.Body) > maxRequestLen {
		return nil, errBadRequest
	}
	var body pb.SignedRequestBody
	if err := proto.Unmarshal(r.Body, &body); err != nil {
		return nil, errBadRequest
	}
	if body.Version != requestVersion {
		return nil, errors.New("unsupported signed friend request version")
	}
	if len(body.PublicKey) != ed25519.PublicKeySize {
		return nil, errBadRequest
	}
	target, err := PeerIDFromBytes(body.Target)
	if err != nil {
		return nil, errBadRequest
	}
	pub := ed25519.PublicKey(body.PublicKey)
	if len(r.Signature) != ed25519.SignatureSize ||
		!ed25519.Verify(pub, append([]byte(requestSigLabel), r.Body...), r.Signature) {
		return nil, errors.New("signed friend request: signature check failed")
	}
	return &SignedRequest{
		PublicKey:   pub,
		ID:          IDFromKey(pub),
		DisplayName: CleanName(body.DisplayName),
		Addresses:   AddressesFromProto(body.Addresses),
		Target:      target,
		SignedAt:    time.Unix(body.SignedAt, 0).UTC(),
		Message:     CleanText(body.Message),
	}, nil
}
