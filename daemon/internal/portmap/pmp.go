// SPDX-License-Identifier: GPL-3.0-or-later

package portmap

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// NAT-PMP (RFC 6886) and its successor PCP (RFC 6887) share the router's
// UDP port 5351. PCP is tried first; a router that only speaks NAT-PMP
// answers it with an "unsupported version" error.

const pmpPort = 5351

var (
	errUnsupportedVersion = errors.New("unsupported protocol version")
	errNoAnswer           = errors.New("no answer")
)

// pmpClient talks to one router.
type pmpClient struct {
	gateway netip.AddrPort
	// tries is how many times a request is sent (250 ms, doubling).
	tries int
}

func newPMPClient(gw netip.Addr, port int) *pmpClient {
	return &pmpClient{gateway: netip.AddrPortFrom(gw, uint16(port)), tries: 4}
}

// exchange sends req and returns the first reply accept likes.
func (c *pmpClient) exchange(ctx context.Context, req []byte, accept func([]byte) bool) ([]byte, netip.Addr, error) {
	conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(c.gateway))
	if err != nil {
		return nil, netip.Addr{}, err
	}
	defer conn.Close()
	local := conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	buf := make([]byte, 1100)
	wait := 250 * time.Millisecond
	for range c.tries {
		if _, err := conn.Write(req); err != nil {
			return nil, local, err
		}
		deadline := time.Now().Add(wait)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		conn.SetReadDeadline(deadline)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break
				}
				// Typically ICMP port unreachable: nothing listens.
				return nil, local, errNoAnswer
			}
			if accept(buf[:n]) {
				return buf[:n], local, nil
			}
		}
		if ctx.Err() != nil {
			return nil, local, ctx.Err()
		}
		wait *= 2
	}
	return nil, local, errNoAnswer
}

// pmpResult is a mapping a router granted.
type pmpResult struct {
	external netip.AddrPort // IP unknown (invalid) for NAT-PMP until asked
	lifetime time.Duration
}

// --- PCP ---------------------------------------------------------------------

const (
	pcpVersion = 2
	pcpOpMap   = 1
	pcpUDP     = 17
)

var pcpResults = map[byte]string{
	1: "unsupported version", 2: "not authorized", 3: "malformed request",
	4: "unsupported opcode", 5: "unsupported option", 6: "malformed option",
	7: "network failure", 8: "no resources", 9: "unsupported protocol",
	10: "user quota exceeded", 11: "cannot provide external address",
	12: "address mismatch", 13: "excessive remote peers",
}

// pcpMap asks for (or, with lifetime 0, deletes) a UDP mapping of
// internalPort, suggesting external.
func (c *pmpClient) pcpMap(ctx context.Context, nonce [12]byte, internalPort uint16, external netip.AddrPort, lifetime time.Duration) (pmpResult, error) {
	// The client address goes in the request, so find the local address
	// facing the router first (exchange dials, but needs the request).
	local, err := localAddrTowards(c.gateway)
	if err != nil {
		return pmpResult{}, err
	}
	req := make([]byte, 60)
	req[0] = pcpVersion
	req[1] = pcpOpMap
	binary.BigEndian.PutUint32(req[4:], uint32(lifetime/time.Second))
	putPCPAddr(req[8:24], local)
	copy(req[24:36], nonce[:])
	req[36] = pcpUDP
	binary.BigEndian.PutUint16(req[40:], internalPort)
	binary.BigEndian.PutUint16(req[42:], external.Port())
	putPCPAddr(req[44:60], external.Addr())

	resp, _, err := c.exchange(ctx, req, func(b []byte) bool {
		if len(b) >= 4 && b[0] == 0 {
			// A NAT-PMP-only router says it doesn't speak this version.
			return true
		}
		return len(b) >= 60 && b[1] == 0x80|pcpOpMap && [12]byte(b[24:36]) == nonce
	})
	if err != nil {
		return pmpResult{}, err
	}
	if resp[0] != pcpVersion {
		return pmpResult{}, errUnsupportedVersion
	}
	if code := resp[3]; code != 0 {
		if code == 1 {
			return pmpResult{}, errUnsupportedVersion
		}
		msg := pcpResults[code]
		if msg == "" {
			msg = fmt.Sprintf("error %d", code)
		}
		return pmpResult{}, fmt.Errorf("PCP: %s", msg)
	}
	ext := netip.AddrFrom16([16]byte(resp[44:60])).Unmap()
	return pmpResult{
		external: netip.AddrPortFrom(ext, binary.BigEndian.Uint16(resp[42:44])),
		lifetime: time.Duration(binary.BigEndian.Uint32(resp[4:8])) * time.Second,
	}, nil
}

func putPCPAddr(b []byte, a netip.Addr) {
	if !a.IsValid() {
		a = netip.IPv4Unspecified()
	}
	v := a.As16() // IPv4 as ::ffff:a.b.c.d, as PCP wants
	copy(b, v[:])
}

func newNonce() [12]byte {
	var n [12]byte
	rand.Read(n[:])
	return n
}

// --- NAT-PMP -----------------------------------------------------------------

var pmpResultCodes = map[uint16]string{
	1: "unsupported version", 2: "not authorized or refused", 3: "network failure",
	4: "out of resources", 5: "unsupported opcode",
}

func pmpError(code uint16) error {
	msg := pmpResultCodes[code]
	if msg == "" {
		msg = fmt.Sprintf("error %d", code)
	}
	return fmt.Errorf("NAT-PMP: %s", msg)
}

// pmpExternalIP asks the router for its external address.
func (c *pmpClient) pmpExternalIP(ctx context.Context) (netip.Addr, error) {
	resp, _, err := c.exchange(ctx, []byte{0, 0}, func(b []byte) bool {
		return len(b) >= 12 && b[0] == 0 && b[1] == 128
	})
	if err != nil {
		return netip.Addr{}, err
	}
	if code := binary.BigEndian.Uint16(resp[2:]); code != 0 {
		return netip.Addr{}, pmpError(code)
	}
	return netip.AddrFrom4([4]byte(resp[8:12])), nil
}

// pmpMap asks for (or, with lifetime 0, deletes) a UDP mapping.
func (c *pmpClient) pmpMap(ctx context.Context, internalPort, externalPort uint16, lifetime time.Duration) (pmpResult, error) {
	req := make([]byte, 12)
	req[1] = 1 // map UDP
	binary.BigEndian.PutUint16(req[4:], internalPort)
	binary.BigEndian.PutUint16(req[6:], externalPort)
	binary.BigEndian.PutUint32(req[8:], uint32(lifetime/time.Second))
	resp, _, err := c.exchange(ctx, req, func(b []byte) bool {
		return len(b) >= 16 && b[0] == 0 && b[1] == 129 && binary.BigEndian.Uint16(b[8:]) == internalPort
	})
	if err != nil {
		return pmpResult{}, err
	}
	if code := binary.BigEndian.Uint16(resp[2:]); code != 0 {
		return pmpResult{}, pmpError(code)
	}
	return pmpResult{
		external: netip.AddrPortFrom(netip.Addr{}, binary.BigEndian.Uint16(resp[10:12])),
		lifetime: time.Duration(binary.BigEndian.Uint32(resp[12:16])) * time.Second,
	}, nil
}

// localAddrTowards is the local address the system would use to reach a.
func localAddrTowards(a netip.AddrPort) (netip.Addr, error) {
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(a))
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap(), nil
}
