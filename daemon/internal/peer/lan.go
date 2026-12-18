// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"time"

	"github.com/zeebo/blake3"
	"golang.org/x/net/ipv4"
)

// LAN discovery: every half minute each node multicasts a small beacon on
// the local network. It carries the node's peer port, a fresh random nonce
// and a tag, BLAKE3(label ‖ public key ‖ nonce). A friend, who knows the
// key, recognizes the tag and connects to the sender's address; anyone else
// sees random bytes that change every time, so beacons can't be linked to
// a key or to each other.

const (
	// DefaultLANPort is the UDP port beacons go to.
	DefaultLANPort = 47532
	lanGroup       = "239.255.47.53"
	lanInterval    = 30 * time.Second
	// lanFresh is how long a beacon's address is tried first.
	lanFresh   = 5 * time.Minute
	beaconSize = 4 + 2 + 8 + 16
	tagLabel   = "relvia-lan-v1\x00"
)

var beaconMagic = []byte("RLV\x01")

func beaconTag(pub ed25519.PublicKey, nonce []byte) [16]byte {
	h := blake3.New()
	h.Write([]byte(tagLabel))
	h.Write(pub)
	h.Write(nonce)
	var tag [16]byte
	copy(tag[:], h.Sum(nil))
	return tag
}

func makeBeacon(pub ed25519.PublicKey, port uint16) []byte {
	b := make([]byte, beaconSize)
	copy(b, beaconMagic)
	binary.BigEndian.PutUint16(b[4:], port)
	rand.Read(b[6:14])
	tag := beaconTag(pub, b[6:14])
	copy(b[14:], tag[:])
	return b
}

// parseBeacon splits a beacon into port, nonce and tag.
func parseBeacon(b []byte) (port uint16, nonce []byte, tag [16]byte, ok bool) {
	if len(b) != beaconSize || !bytes.Equal(b[:4], beaconMagic) {
		return 0, nil, tag, false
	}
	port = binary.BigEndian.Uint16(b[4:])
	copy(tag[:], b[14:])
	return port, b[6:14], tag, port != 0
}

type lanDiscovery struct {
	m     *Manager
	group *net.UDPAddr
	recv  *net.UDPConn
	send  *net.UDPConn
	wake  chan struct{}
	stop  chan struct{}
	done  chan struct{}
	limit *bucket
}

// startLANLocked starts discovery if it's on and we listen beyond
// loopback.
func (m *Manager) startLANLocked() {
	if m.lan != nil || !m.lanDiscovery || m.udp == nil || m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	if listenAddrPort(m.udp).Addr().IsLoopback() {
		return
	}
	port := m.opts.LANPort
	if port == 0 {
		port = DefaultLANPort
	}
	l, err := newLANDiscovery(m, port)
	if err != nil {
		m.log.Warn("LAN discovery unavailable", "err", err)
		return
	}
	m.lan = l
	go l.run(listenAddrPort(m.udp).Port())
}

func (m *Manager) stopLAN() {
	m.mu.Lock()
	l := m.lan
	m.lan = nil
	m.mu.Unlock()
	if l != nil {
		close(l.stop)
		l.recv.Close()
		l.send.Close()
		<-l.done
	}
}

func newLANDiscovery(m *Manager, port int) (*lanDiscovery, error) {
	group := &net.UDPAddr{IP: net.ParseIP(lanGroup), Port: port}
	// ListenMulticastUDP sets SO_REUSEADDR, so several daemons on one
	// machine can all listen.
	recv, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		return nil, err
	}
	send, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		recv.Close()
		return nil, err
	}
	l := &lanDiscovery{m: m, group: group, recv: recv, send: send,
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
		limit: newBucket(50, 50*time.Millisecond)}
	l.join()
	sp := ipv4.NewPacketConn(send)
	sp.SetMulticastTTL(1)
	sp.SetMulticastLoopback(true)
	return l, nil
}

// multicastInterfaces lists the interfaces beacons go out on.
func multicastInterfaces() []net.Interface {
	var out []net.Interface
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp != 0 && ifc.Flags&net.FlagMulticast != 0 && ifc.Flags&net.FlagLoopback == 0 {
			out = append(out, ifc)
		}
	}
	return out
}

// join listens for beacons on every interface (again after a network
// change; joining twice is harmless).
func (l *lanDiscovery) join() {
	p := ipv4.NewPacketConn(l.recv)
	for _, ifc := range multicastInterfaces() {
		p.JoinGroup(&ifc, l.group)
	}
}

func (l *lanDiscovery) announce(port uint16) {
	b := makeBeacon(l.m.opts.Identity.Public, port)
	sp := ipv4.NewPacketConn(l.send)
	sent := false
	for _, ifc := range multicastInterfaces() {
		if sp.SetMulticastInterface(&ifc) != nil {
			continue
		}
		if _, err := sp.WriteTo(b, nil, l.group); err == nil {
			sent = true
		}
	}
	if !sent {
		l.send.WriteTo(b, l.group)
	}
}

func (l *lanDiscovery) run(port uint16) {
	defer close(l.done)
	go l.read()
	t := time.NewTicker(lanInterval)
	defer t.Stop()
	for {
		l.announce(port)
		select {
		case <-t.C:
		case <-l.wake:
			l.join()
		case <-l.stop:
			return
		}
	}
}

// poke announces now (after a network change).
func (l *lanDiscovery) poke() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *lanDiscovery) read() {
	buf := make([]byte, 512)
	for {
		n, from, err := l.recv.ReadFromUDPAddrPort(buf)
		if err != nil {
			select {
			case <-l.stop:
				return
			default:
			}
			time.Sleep(time.Second)
			continue
		}
		if !l.limit.allow() {
			continue
		}
		l.m.beaconReceived(buf[:n], from.Addr().Unmap())
	}
}

// beaconReceived checks a beacon against every friend we're not connected
// to, and on a match dials them at the sender's address.
func (m *Manager) beaconReceived(b []byte, src netip.Addr) {
	port, nonce, tag, ok := parseBeacon(b)
	if !ok || beaconTag(m.opts.Identity.Public, nonce) == tag {
		return // malformed, or our own
	}
	addr := netip.AddrPortFrom(src, port)
	m.mu.Lock()
	var found *friend
	for _, f := range m.friends {
		if f.sess == nil && beaconTag(f.rec.PublicKey, nonce) == tag {
			found = f
			break
		}
	}
	if found == nil {
		m.mu.Unlock()
		return
	}
	isNew := found.lanAddr != addr || time.Since(found.lanAt) > lanFresh
	found.lanAddr, found.lanAt = addr, time.Now()
	id := found.rec.ID
	if isNew {
		select {
		case found.wake <- struct{}{}:
		default:
		}
	}
	m.mu.Unlock()
	if isNew {
		m.log.Info("friend found on the local network", "peer", id.Fingerprint(), "addr", addr)
	}
}
