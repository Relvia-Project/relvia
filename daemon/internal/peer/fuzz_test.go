// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"google.golang.org/protobuf/proto"

	pb "git.drakia.xyz/Relvia/slop/daemon/proto"
)

// FuzzReadFrame feeds a friend's stream of framed messages to readFrame:
// it must never panic, and what it accepts must survive a round trip.
func FuzzReadFrame(f *testing.F) {
	var seed bytes.Buffer
	for _, env := range []*pb.Envelope{
		{},
		{Msg: &pb.Envelope_Hello{Hello: &pb.Hello{ProtocolVersion: 1, DisplayName: "Alex",
			Features: []string{"lists"}, Addresses: []*pb.Address{{Port: 47530}}}}},
		{Msg: &pb.Envelope_Ping{Ping: &pb.Ping{}}},
	} {
		if err := writeFrame(&seed, env); err != nil {
			f.Fatal(err)
		}
	}
	f.Add(seed.Bytes())
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{0, 0, 0, 3, 0x0a, 0x01})

	f.Fuzz(func(t *testing.T, data []byte) {
		r := bytes.NewReader(data)
		for range 64 {
			env, err := readFrame(r)
			if err != nil {
				return
			}
			var buf bytes.Buffer
			if err := writeFrame(&buf, env); err != nil {
				t.Fatalf("re-encoding a decoded frame: %v", err)
			}
			again, err := readFrame(&buf)
			if err != nil || !proto.Equal(env, again) {
				t.Fatalf("round trip changed the message: %v", err)
			}
		}
	})
}

// FuzzParseBeacon feeds LAN discovery packets (from anyone on the network)
// to parseBeacon.
func FuzzParseBeacon(f *testing.F) {
	pub, _, _ := ed25519.GenerateKey(nil)
	f.Add(makeBeacon(pub, 47530))
	f.Add([]byte("RLV\x01"))
	f.Fuzz(func(t *testing.T, b []byte) {
		port, nonce, _, ok := parseBeacon(b)
		if ok && (port == 0 || len(nonce) != 8 || len(b) != beaconSize) {
			t.Fatalf("accepted a bad beacon: port %d, nonce %x", port, nonce)
		}
	})
}
