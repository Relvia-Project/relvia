// SPDX-License-Identifier: GPL-3.0-or-later

package stun

import (
	"net"
	"net/netip"
)

// Server answers Binding requests on a UDP socket. It's for tests and the
// Docker NAT test, not for production use.
type Server struct {
	Conn *net.UDPConn
	// Map changes the address reported (default: the source as seen). A
	// test can report another port, as a symmetric NAT would show.
	Map func(netip.AddrPort) netip.AddrPort
}

// Listen opens a server on addr ("127.0.0.1:0" for a test).
func Listen(addr string) (*Server, error) {
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	c, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, err
	}
	return &Server{Conn: c}, nil
}

// Addr is the address the server listens at.
func (s *Server) Addr() netip.AddrPort {
	return s.Conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// Serve answers until the socket is closed.
func (s *Server) Serve() error {
	buf := make([]byte, 1500)
	for {
		n, from, err := s.Conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		if !IsRequest(buf[:n]) {
			continue
		}
		seen := netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if s.Map != nil {
			seen = s.Map(seen)
		}
		s.Conn.WriteToUDPAddrPort(Response(Transaction(buf[:n]), seen), from)
	}
}

// Close stops the server.
func (s *Server) Close() error { return s.Conn.Close() }
