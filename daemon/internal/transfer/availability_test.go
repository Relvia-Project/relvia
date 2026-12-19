// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/index"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// sendCounter is a Peers that counts the messages sent to each friend.
type sendCounter struct {
	mu   sync.Mutex
	sent map[identity.PeerID]int
}

func (s *sendCounter) OpenStream(context.Context, identity.PeerID) (*quic.Stream, error) {
	return nil, nil
}
func (s *sendCounter) HasFeature(identity.PeerID, string) bool { return true }
func (s *sendCounter) Online() []identity.PeerID               { return nil }
func (s *sendCounter) RTT(identity.PeerID) time.Duration       { return 0 }
func (s *sendCounter) Send(id identity.PeerID, _ *pb.Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent[id]++
	return nil
}

func (s *sendCounter) count(id identity.PeerID) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent[id]
}

// TestHaveQueryRateLimit: a friend flooding HaveQuerys gets answers to a
// burst of them, the rest are dropped, other friends are unaffected, and a
// friend that reconnects starts afresh.
func TestHaveQueryRateLimit(t *testing.T) {
	peers := &sendCounter{sent: map[identity.PeerID]int{}}
	m := NewManager(context.Background(), ManagerOptions{Peers: peers, Log: testLog(),
		HasComplete: func(identity.PeerID, []byte, int64) bool { return true }})
	query := &pb.Envelope{Msg: &pb.Envelope_HaveQuery{HaveQuery: &pb.HaveQuery{
		RootHash: make([]byte, index.HashSize), Size: 1}}}
	flooder, other := identity.PeerID{1}, identity.PeerID{2}

	// settled waits for p's answers to reach at least want, then for any
	// still on their way.
	settled := func(p identity.PeerID, want int) int {
		t.Helper()
		eventually(t, "answers", func() bool { return peers.count(p) >= want })
		time.Sleep(200 * time.Millisecond)
		return peers.count(p)
	}

	for range 10 * haveQueryBurst {
		m.HandleMessage(flooder, query)
	}
	m.HandleMessage(other, query)
	// A few tokens may refill while the flood is sent.
	if n := settled(flooder, haveQueryBurst); n > haveQueryBurst+2 {
		t.Fatalf("%d of %d queries answered, want about %d", n, 10*haveQueryBurst, haveQueryBurst)
	}
	if n := settled(other, 1); n != 1 {
		t.Fatalf("the other friend got %d answers, want 1", n)
	}

	before := peers.count(flooder)
	m.PeerGone(flooder)
	for range haveQueryBurst {
		m.HandleMessage(flooder, query)
	}
	if n := settled(flooder, before+haveQueryBurst); n != before+haveQueryBurst {
		t.Fatalf("after reconnecting: %d answers, want %d", n-before, haveQueryBurst)
	}
}
