// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"bytes"
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"google.golang.org/protobuf/proto"

	pb "git.drakia.xyz/Relvia/relvia/daemon/proto"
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

// FuzzRelayPackets feeds what arrives on a relay stream (from the relaying
// friend, or anyone it forwards) to a relayPacketConn: it must never panic
// or return more than the packet, and must stop at the first bad frame.
func FuzzRelayPackets(f *testing.F) {
	f.Add([]byte{0, 3, 'a', 'b', 'c', 0, 0, 0, 1, 'x'})
	f.Add([]byte{0xff, 0xff})
	f.Add([]byte{0, 5, 'a'})
	f.Fuzz(func(t *testing.T, data []byte) {
		c := newRelayPacketConn(readOnlyStream{bytes.NewReader(data)}, relayAddr{}, relayAddr{})
		defer c.Close()
		buf := make([]byte, maxRelayPacket)
		for range len(data) + 1 {
			n, _, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			if n > maxRelayPacket {
				t.Fatalf("packet of %d bytes", n)
			}
		}
		t.Fatal("more packets than bytes")
	})
}

// readOnlyStream is a relayStream that reads from r and discards writes.
type readOnlyStream struct{ r *bytes.Reader }

func (s readOnlyStream) Read(p []byte) (int, error)       { return s.r.Read(p) }
func (s readOnlyStream) Write(p []byte) (int, error)      { return len(p), nil }
func (s readOnlyStream) SetWriteDeadline(time.Time) error { return nil }
func (s readOnlyStream) Close() error                     { return nil }
func (s readOnlyStream) CancelRead(quic.StreamErrorCode)  {}
func (s readOnlyStream) CancelWrite(quic.StreamErrorCode) {}
