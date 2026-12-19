// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// A relayed connection is an ordinary QUIC connection whose packets travel
// over a stream through the relaying friend instead of over UDP. Each end
// wraps its relay stream in a relayPacketConn and hands it to its own
// quic.Transport. On the stream, each packet is preceded by its length (2
// bytes, big-endian).

const (
	// maxRelayPacket bounds one packet. QUIC's are at most 1452 bytes
	// (protocol.MaxPacketBufferSize).
	maxRelayPacket = 2048
	// relayQueue is how many packets wait to be written (or read) before
	// new ones are dropped, as a full UDP socket buffer would.
	relayQueue = 256
	// relayDrain bounds how long Close spends writing queued packets.
	relayDrain = time.Second
)

var errRelayFrame = errors.New("relay: packet too large")

// relayStream is the part of a *quic.Stream a relayPacketConn uses.
type relayStream interface {
	io.ReadWriter
	SetWriteDeadline(time.Time) error
	Close() error
	CancelRead(quic.StreamErrorCode)
	CancelWrite(quic.StreamErrorCode)
}

// relayAddr names the far end of a relayed connection: peer, through via.
type relayAddr struct {
	via, peer identity.PeerID
}

func (a relayAddr) Network() string { return "relay" }
func (a relayAddr) String() string  { return "relay/" + a.via.Fingerprint() }

// relayPacketConn is a net.PacketConn over a relay stream. Writes never
// block: a packet that doesn't fit in the queue is dropped, so the QUIC
// connection inside sees loss (and slows down) rather than a growing delay.
type relayPacketConn struct {
	st     relayStream
	local  net.Addr
	remote net.Addr

	in  chan []byte // filled by readLoop, closed when it ends
	out chan []byte // drained by writeLoop

	done      chan struct{}
	closeOnce sync.Once
	readErr   error // set before in is closed
	writeDone chan struct{}

	dmu      sync.Mutex
	deadline time.Time
	dtimer   *time.Timer
	dexpired chan struct{} // closed when the read deadline passes
	dchanged chan struct{} // closed (and replaced) when it's set

	dropped atomic.Int64
}

func newRelayPacketConn(st relayStream, local, remote net.Addr) *relayPacketConn {
	c := &relayPacketConn{
		st:        st,
		local:     local,
		remote:    remote,
		in:        make(chan []byte, relayQueue),
		out:       make(chan []byte, relayQueue),
		done:      make(chan struct{}),
		writeDone: make(chan struct{}),
		dexpired:  make(chan struct{}),
		dchanged:  make(chan struct{}),
	}
	go c.readLoop()
	go c.writeLoop()
	return c
}

func (c *relayPacketConn) readLoop() {
	defer close(c.in)
	var hdr [2]byte
	for {
		if _, err := io.ReadFull(c.st, hdr[:]); err != nil {
			c.readErr = err
			return
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		if n > maxRelayPacket {
			c.readErr = errRelayFrame
			return
		}
		pkt := make([]byte, n)
		if _, err := io.ReadFull(c.st, pkt); err != nil {
			c.readErr = err
			return
		}
		select {
		case c.in <- pkt:
		case <-c.done:
			c.readErr = net.ErrClosed
			return
		}
	}
}

// writeLoop writes queued packets, several per stream write when they
// pile up. After Close it writes what's still queued, finishes the stream
// and stops reading it.
func (c *relayPacketConn) writeLoop() {
	defer close(c.writeDone)
	buf := make([]byte, 0, 64<<10)
	add := func(pkt []byte) {
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(pkt)))
		buf = append(buf, pkt...)
	}
	flush := func() bool {
		_, err := c.st.Write(buf)
		buf = buf[:0]
		return err == nil
	}
	for {
		select {
		case pkt := <-c.out:
			add(pkt)
			for more := true; more && len(buf) < cap(buf)-maxRelayPacket-2; {
				select {
				case pkt := <-c.out:
					add(pkt)
				default:
					more = false
				}
			}
			if !flush() {
				c.Close()
				c.st.CancelRead(streamRefused)
				return
			}
		case <-c.done:
			for more := true; more; {
				select {
				case pkt := <-c.out:
					add(pkt)
				default:
					more = false
				}
			}
			if len(buf) > 0 {
				flush()
			}
			c.st.Close()
			c.st.CancelRead(streamRefused)
			return
		}
	}
}

// ReadFrom returns the next packet, from the far end.
func (c *relayPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		c.dmu.Lock()
		expired, changed := c.dexpired, c.dchanged
		c.dmu.Unlock()
		select {
		case pkt, ok := <-c.in:
			if !ok {
				if c.readErr != nil {
					return 0, nil, c.readErr
				}
				return 0, nil, net.ErrClosed
			}
			return copy(p, pkt), c.remote, nil
		case <-expired:
			return 0, nil, os.ErrDeadlineExceeded
		case <-changed:
			// The deadline moved; wait again with the new one.
		case <-c.done:
			return 0, nil, net.ErrClosed
		}
	}
}

// WriteTo queues a packet for the far end (addr is ignored: there's only
// one). A packet that doesn't fit in the queue is dropped.
func (c *relayPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
	}
	if len(p) > maxRelayPacket {
		c.dropped.Add(1)
		return len(p), nil
	}
	select {
	case c.out <- append([]byte(nil), p...):
	default:
		c.dropped.Add(1)
	}
	return len(p), nil
}

// Close stops reads and writes. Packets already queued are still written
// (for at most relayDrain), then the stream is finished.
func (c *relayPacketConn) Close() error {
	c.closeOnce.Do(func() {
		c.st.SetWriteDeadline(time.Now().Add(relayDrain))
		close(c.done)
		c.dmu.Lock()
		if c.dtimer != nil {
			c.dtimer.Stop()
		}
		c.dmu.Unlock()
	})
	return nil
}

// closed is closed once Close has run and the stream is finished.
func (c *relayPacketConn) closed() <-chan struct{} { return c.writeDone }

func (c *relayPacketConn) LocalAddr() net.Addr { return c.local }

func (c *relayPacketConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

// SetWriteDeadline does nothing: writes never block.
func (c *relayPacketConn) SetWriteDeadline(time.Time) error { return nil }

func (c *relayPacketConn) SetReadDeadline(t time.Time) error {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	if c.dtimer != nil {
		c.dtimer.Stop()
		c.dtimer = nil
	}
	c.deadline = t
	select {
	case <-c.dexpired:
		c.dexpired = make(chan struct{})
	default:
	}
	if !t.IsZero() {
		if d := time.Until(t); d <= 0 {
			close(c.dexpired)
		} else {
			expired := c.dexpired
			c.dtimer = time.AfterFunc(d, func() {
				c.dmu.Lock()
				defer c.dmu.Unlock()
				if c.dexpired == expired && c.deadline.Equal(t) {
					close(expired)
				}
			})
		}
	}
	close(c.dchanged)
	c.dchanged = make(chan struct{})
	return nil
}

// SetReadBuffer and SetWriteBuffer keep quic-go from warning that it can't
// size a UDP socket's buffers: there is none.
func (c *relayPacketConn) SetReadBuffer(int) error  { return nil }
func (c *relayPacketConn) SetWriteBuffer(int) error { return nil }
