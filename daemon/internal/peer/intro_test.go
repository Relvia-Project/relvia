// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"testing"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// TestIntroAnswerFromWrongFriend: an introduction answer from a friend
// other than the one asked doesn't use up the relay; the right one's does.
func TestIntroAnswerFromWrongFriend(t *testing.T) {
	from, target, other := identity.PeerID{1}, identity.PeerID{2}, identity.PeerID{3}
	m := &Manager{relays: map[uint64]*introRelay{}, friends: map[identity.PeerID]*friend{}}
	rel := &introRelay{from: from, target: target, timer: time.AfterFunc(time.Hour, func() {})}
	defer rel.timer.Stop()
	m.relays[7] = rel

	m.introAnswered(&session{peer: other}, &pb.IntroAnswer{Nonce: 7, Ok: true})
	if m.relays[7] != rel {
		t.Fatal("an answer from another friend used up the relay")
	}
	m.introAnswered(&session{peer: target}, &pb.IntroAnswer{Nonce: 7, Ok: true})
	if m.relays[7] != nil {
		t.Fatal("the target's answer didn't use the relay")
	}
}
