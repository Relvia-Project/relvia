// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

const (
	pingInterval = 30 * time.Second
	writeTimeout = 10 * time.Second
	// A peer that doesn't answer pings for this long is dropped, even if
	// QUIC keeps the connection alive.
	pongTimeout = 2*pingInterval + 10*time.Second
)

// session is a live, authenticated connection to a friend.
type session struct {
	m           *Manager
	log         *slog.Logger
	peer        identity.PeerID
	conn        *quic.Conn
	ctrl        *quic.Stream // the control stream
	outgoing    bool         // we dialed it
	features    []string     // from their Hello
	version     string       // their software version, from their Hello
	connectedAt time.Time
	remoteAddr  string
	// observed is where they see our connection coming from (from their
	// Hello); via and introducedBy say how the connection was made.
	observed     netip.AddrPort
	via          string
	introducedBy identity.PeerID
	// relayedBy is the friend relaying the connection (zero: direct).
	relayedBy identity.PeerID
	// relays: they relay for friends now (from their Reachability).
	relays atomic.Bool
	// lastDialBack rate-limits their dial-back requests (reader only).
	lastDialBack time.Time
	// suggestLimit limits their friend suggestions.
	suggestLimit *bucket
	// askedDialBack is when we last asked them for one (guarded by m.mu).
	askedDialBack time.Time

	done      chan struct{}
	closeOnce sync.Once
	// ready is closed once others may send: for a connection the friend
	// dialed, after our Hello reply, which must be the first message they
	// read. The session is visible to other goroutines before that.
	ready chan struct{}

	wmu       sync.Mutex
	rtt       atomic.Int64 // nanoseconds; 0 until the first pong
	pingNonce atomic.Uint64
	// Monotonic offsets from connectedAt.
	pingSent atomic.Int64 // when the outstanding ping was sent
	lastPong atomic.Int64
}

func newSession(m *Manager, peer identity.PeerID, conn *quic.Conn, ctrl *quic.Stream, outgoing bool, features []string) *session {
	s := &session{
		m:           m,
		peer:        peer,
		conn:        conn,
		ctrl:        ctrl,
		outgoing:    outgoing,
		features:    features,
		connectedAt: time.Now(),
		remoteAddr:  addrString(conn.RemoteAddr()),
		done:        make(chan struct{}),
		ready:       make(chan struct{}),

		suggestLimit: newBucket(suggestBurst, suggestInterval),
	}
	if outgoing {
		close(s.ready) // they've sent their Hello, and wait for nothing more
	}
	s.log = m.log.With("peer", peer.Fingerprint(), "addr", s.remoteAddr)
	return s
}

// relayed reports whether the connection goes through a relaying friend.
func (s *session) relayed() bool { return s.relayedBy != (identity.PeerID{}) }

// has reports whether the friend announced a feature.
func (s *session) has(feature string) bool { return slices.Contains(s.features, feature) }

// dialer is the peer that opened the connection.
func (s *session) dialer() identity.PeerID {
	if s.outgoing {
		return s.m.opts.Identity.ID
	}
	return s.peer
}

func (s *session) elapsed() int64 { return int64(time.Since(s.connectedAt)) }

// RTT is the latest ping round trip (0 if not measured yet).
func (s *session) RTT() time.Duration { return time.Duration(s.rtt.Load()) }

// pathRTT is QUIC's smoothed round-trip time, known from the handshake on
// (RTT waits for the first pong).
func (s *session) pathRTT() time.Duration { return s.conn.ConnectionStats().SmoothedRTT }

func (s *session) send(env *pb.Envelope) error {
	select {
	case <-s.ready:
	case <-s.conn.Context().Done():
		return context.Cause(s.conn.Context())
	}
	return s.write(env)
}

func (s *session) write(env *pb.Envelope) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.ctrl.SetWriteDeadline(time.Now().Add(writeTimeout))
	return writeFrame(s.ctrl, env)
}

// sendHello sends our Hello reply on a connection the friend dialed, then
// lets other messages through.
func (s *session) sendHello(hello *pb.Envelope) error {
	defer close(s.ready)
	return s.write(hello)
}

// close ends the session with an application error code.
func (s *session) close(code quic.ApplicationErrorCode, reason string) {
	s.closeOnce.Do(func() {
		s.conn.CloseWithError(code, reason)
	})
}

// run serves the control stream until the connection ends.
func (s *session) run() {
	defer close(s.done)
	defer s.close(codeNormal, "")
	go s.pinger()
	go s.acceptStreams()
	for {
		env, err := readFrame(s.ctrl)
		if err != nil {
			if !errors.Is(err, io.EOF) && s.conn.Context().Err() == nil {
				s.log.Debug("control stream error", "err", err)
				s.close(codeProtocol, "control stream error")
			}
			return
		}
		switch msg := env.Msg.(type) {
		case *pb.Envelope_Ping:
			if err := s.send(&pb.Envelope{Msg: &pb.Envelope_Pong{Pong: &pb.Pong{Nonce: msg.Ping.Nonce}}}); err != nil {
				return
			}
		case *pb.Envelope_Pong:
			if msg.Pong.Nonce == s.pingNonce.Load() {
				now := s.elapsed()
				s.lastPong.Store(now)
				// Windows' clock ticks coarsely, so a loopback round trip
				// can measure as zero; keep "measured" distinct from 0.
				rtt := max(time.Duration(now-s.pingSent.Load()), time.Microsecond)
				s.rtt.Store(int64(rtt))
				s.m.sessionUpdated(s)
			}
		case *pb.Envelope_ProfileUpdate:
			s.m.profileReceived(s, msg.ProfileUpdate.DisplayName, msg.ProfileUpdate.Addresses)
		case *pb.Envelope_Hello:
			// Only valid as the first message; ignore repeats.
		case *pb.Envelope_Reachability:
			s.m.reachReceived(s, msg.Reachability)
		case *pb.Envelope_DialBackRequest:
			s.m.dialBackRequested(s, msg.DialBackRequest)
		case *pb.Envelope_DialBackResult:
			s.m.dialBackReported(s, msg.DialBackResult)
		case *pb.Envelope_IntroRequest:
			s.m.introRequested(s, msg.IntroRequest)
		case *pb.Envelope_IntroOffer:
			s.m.introOffered(s, msg.IntroOffer)
		case *pb.Envelope_IntroAnswer:
			s.m.introAnswered(s, msg.IntroAnswer)
		case *pb.Envelope_IntroReply:
			s.m.introReplied(s, msg.IntroReply)
		case *pb.Envelope_RequestForward:
			s.m.forwardRequested(s, msg.RequestForward)
		case *pb.Envelope_ForwardedRequest:
			s.m.forwardedRequestReceived(s, msg.ForwardedRequest)
		case *pb.Envelope_RequestForwardReply:
			s.m.forwardReplied(s, msg.RequestForwardReply)
		case *pb.Envelope_FriendSuggestion:
			s.m.suggestionReceived(s, msg.FriendSuggestion)
		case *pb.Envelope_FriendSuggestionReply:
			s.m.suggestionReplied(s, msg.FriendSuggestionReply)
		default:
			// Messages for other components (file lists, ...); unknown
			// ones from a newer version are ignored there.
			if h := s.m.opts.OnMessage; h != nil {
				if !s.deliver(h, env) {
					return
				}
			}
		}
	}
}

// acceptStreams hands each stream the friend opens to OnStream, with its
// first frame.
func (s *session) acceptStreams() {
	for {
		st, err := s.conn.AcceptStream(s.conn.Context())
		if err != nil {
			return
		}
		if !s.m.trackHandler() {
			st.CancelRead(streamRefused)
			st.CancelWrite(streamRefused)
			return
		}
		go func() {
			defer s.m.handlers.Done()
			st.SetReadDeadline(time.Now().Add(helloTimeout))
			env, err := readFrame(st)
			st.SetReadDeadline(time.Time{})
			if err == nil && s.relayStream(env, st) {
				return
			}
			h := s.m.opts.OnStream
			if err != nil || h == nil {
				st.CancelRead(streamRefused)
				st.CancelWrite(streamRefused)
				return
			}
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("stream handler panicked", "panic", r, "stack", string(debug.Stack()))
					st.CancelRead(streamRefused)
					st.CancelWrite(streamRefused)
				}
			}()
			h(s.peer, env, st)
		}()
	}
}

// trackHandler counts a new stream handler for Stop to wait for; false once
// the manager is stopping. Stop cancels m.ctx before it takes mu, so an Add
// made here under mu either happens before Stop waits or not at all.
func (m *Manager) trackHandler() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return false
	}
	m.handlers.Add(1)
	return true
}

// relayStream serves a stream opened for relaying, reporting false for
// any other.
func (s *session) relayStream(env *pb.Envelope, st *quic.Stream) bool {
	req, offer := env.GetRelayRequest(), env.GetRelayOffer()
	if req == nil && offer == nil {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("relay handler panicked", "panic", r, "stack", string(debug.Stack()))
			st.CancelRead(streamRefused)
			st.CancelWrite(streamRefused)
		}
	}()
	if req != nil {
		s.m.relayRequested(s, req, st)
	} else {
		s.m.relayOffered(s, offer, st)
	}
	return true
}

// deliver hands a control message to OnMessage. A handler that panics on
// what a friend sent must not take the daemon down: log it, close the
// session and report false.
func (s *session) deliver(h func(identity.PeerID, *pb.Envelope), env *pb.Envelope) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("message handler panicked", "panic", r, "stack", string(debug.Stack()))
			s.close(codeProtocol, "internal error")
			ok = false
		}
	}()
	h(s.peer, env)
	return true
}

func (s *session) pinger() {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		var b [8]byte
		rand.Read(b[:])
		nonce := binary.LittleEndian.Uint64(b[:])
		s.pingNonce.Store(nonce)
		s.pingSent.Store(s.elapsed())
		if err := s.send(&pb.Envelope{Msg: &pb.Envelope_Ping{Ping: &pb.Ping{Nonce: nonce}}}); err != nil {
			return
		}
		select {
		case <-t.C:
		case <-s.done:
			return
		}
		if time.Duration(s.elapsed()-s.lastPong.Load()) > pongTimeout {
			s.log.Info("peer stopped answering pings")
			s.close(codeProtocol, "ping timeout")
			return
		}
	}
}
