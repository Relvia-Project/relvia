// SPDX-License-Identifier: GPL-3.0-or-later

package stun

import (
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	for _, addr := range []string{"192.0.2.1:32853", "[2001:db8:1234:5678:11:2233:4455:6677]:32853"} {
		ap := netip.MustParseAddrPort(addr)
		id, req := NewRequest()
		if !IsRequest(req) || Transaction(req) != id {
			t.Fatal("bad request")
		}
		resp := Response(id, ap)
		if IsRequest(resp) || Transaction(resp) != id {
			t.Fatal("bad response header")
		}
		got, err := ParseResponse(resp)
		if err != nil || got != ap {
			t.Fatalf("%s: got %v, %v", addr, got, err)
		}
	}
}

// The sample response from RFC 5769 §2.2 (IPv4, with SOFTWARE,
// MESSAGE-INTEGRITY and FINGERPRINT attributes).
func TestRFC5769Vector(t *testing.T) {
	raw := strings.Join(strings.Fields(`
		0101003c2112a442b7e7a701bc34d686fa87dfae
		8022000b7465737420766563746f7220
		002000080001a147e112a643
		000800142b91f599fd9e90c38c7489f92af9ba53f06be7d7
		80280004c07d4c96`), "")
	b, err := hex.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseResponse(b)
	if err != nil || got != netip.MustParseAddrPort("192.0.2.1:32853") {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestMalformed(t *testing.T) {
	id, _ := NewRequest()
	good := Response(id, netip.MustParseAddrPort("192.0.2.1:1"))
	for name, b := range map[string][]byte{
		"short":     good[:10],
		"quic":      append([]byte{0xC0}, good[1:]...),
		"cookie":    append(append(append([]byte{}, good[:4]...), 0, 0, 0, 0), good[8:]...),
		"truncated": good[:len(good)-2],
	} {
		if _, err := ParseResponse(b); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	// An error answer.
	e := append([]byte{}, good[:20]...)
	e[1] = 0x11
	e = append(e, 0, 9, 0, 8, 0, 0, 4, 20, 'n', 'o', 'p', 'e')
	e[3] = 12
	if _, err := ParseResponse(e); err == nil || !strings.Contains(err.Error(), "420 nope") {
		t.Errorf("error answer: %v", err)
	}
}

func TestServer(t *testing.T) {
	s, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go s.Serve()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	id, req := NewRequest()
	c.WriteToUDPAddrPort(req, s.Addr())
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseResponse(buf[:n])
	if err != nil || Transaction(buf[:n]) != id || got != c.LocalAddr().(*net.UDPAddr).AddrPort() {
		t.Fatalf("got %v, %v (want %v)", got, err, c.LocalAddr())
	}
}
