// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"crypto/ed25519"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

func TestSignedRequestRoundTrip(t *testing.T) {
	a, _ := Generate()
	c, _ := Generate()
	now := time.Unix(1_800_000_000, 0).UTC()
	addrs := []string{"192.0.2.1:47530", "host.example:5"}
	sr, err := a.SignRequest("  Alice\n", addrs, c.ID, " Hi,\n it's\u202e Alice ", now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseSignedRequest(sr)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != a.ID || !got.PublicKey.Equal(a.Public) || got.Target != c.ID || !got.SignedAt.Equal(now) ||
		got.DisplayName != "Alice" || got.Message != "Hi, it's Alice" || !slices.Equal(got.Addresses, addrs) {
		t.Fatalf("got %+v", got)
	}
}

func TestSignedRequestRejected(t *testing.T) {
	a, _ := Generate()
	m, _ := Generate()
	c, _ := Generate()
	sr, err := a.SignRequest("Alice", nil, c.ID, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var body pb.SignedRequestBody
	if err := proto.Unmarshal(sr.Body, &body); err != nil {
		t.Fatal(err)
	}
	resign := func(edit func(*pb.SignedRequestBody), signer *Identity) *pb.SignedRequest {
		b := proto.Clone(&body).(*pb.SignedRequestBody)
		edit(b)
		raw := mustMarshal(t, b)
		return &pb.SignedRequest{Body: raw, Signature: ed25519.Sign(signer.Private, append([]byte(requestSigLabel), raw...))}
	}
	cases := map[string]*pb.SignedRequest{
		"nil": nil,
		// The body changed after signing: another target, so whoever passes
		// it on can't redirect it.
		"retargeted": {Body: mustMarshal(t, func() *pb.SignedRequestBody {
			b := proto.Clone(&body).(*pb.SignedRequestBody)
			b.Target = m.ID[:]
			return b
		}()), Signature: sr.Signature},
		// Signed by someone else than the key it names.
		"other signer":  resign(func(*pb.SignedRequestBody) {}, m),
		"no signature":  {Body: sr.Body},
		"short key":     resign(func(b *pb.SignedRequestBody) { b.PublicKey = b.PublicKey[:31] }, a),
		"bad target":    resign(func(b *pb.SignedRequestBody) { b.Target = []byte{1, 2, 3} }, a),
		"newer version": resign(func(b *pb.SignedRequestBody) { b.Version = 2 }, a),
		"garbage body":  {Body: []byte{0xff, 0xff, 0xff}, Signature: sr.Signature},
		"oversized":     {Body: make([]byte, maxRequestLen+1), Signature: sr.Signature},
	}
	for name, in := range cases {
		if got, err := ParseSignedRequest(in); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
}

func mustMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	raw, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func FuzzParseSignedRequest(f *testing.F) {
	a, _ := Generate()
	sr, _ := a.SignRequest("Fuzz", []string{"192.0.2.1:47530", "h.example:1"}, a.ID, "Hello", time.Now())
	f.Add(sr.Body, sr.Signature)
	f.Add([]byte{}, []byte{})
	f.Fuzz(func(t *testing.T, body, sig []byte) {
		r, err := ParseSignedRequest(&pb.SignedRequest{Body: body, Signature: sig})
		if err != nil {
			return
		}
		if len(r.PublicKey) != 32 || r.ID != IDFromKey(r.PublicKey) || len(r.Addresses) > MaxAddresses {
			t.Fatalf("accepted invalid request: %+v", r)
		}
		for _, addr := range r.Addresses {
			if _, err := ParseAddress(addr); err != nil {
				t.Fatalf("accepted address %q that doesn't parse: %v", addr, err)
			}
		}
		if CleanText(r.Message) != r.Message {
			t.Fatalf("message not clean: %q", r.Message)
		}
		if CleanName(r.DisplayName) != r.DisplayName {
			t.Fatalf("name not clean: %q", r.DisplayName)
		}
	})
}
