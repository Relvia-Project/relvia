// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
)

// piece is how many bytes are sent or received per limiter wait.
const piece = 16 << 10

// Limit is a speed limit in bytes per second, 0 for none.
type Limit = int64

// Limits holds the speed limits: for all transfers together and per
// friend, upload and download each. A byte counts against both its
// friend's limit and the overall one.
type Limits struct {
	mu       sync.Mutex
	up, down *rate.Limiter
	friends  map[identity.PeerID]*friendLimits
}

type friendLimits struct {
	up, down *rate.Limiter
}

// NewLimits creates limits with none set.
func NewLimits() *Limits {
	return &Limits{up: newLimiter(0), down: newLimiter(0), friends: map[identity.PeerID]*friendLimits{}}
}

func newLimiter(l Limit) *rate.Limiter {
	lim := rate.NewLimiter(rate.Inf, piece)
	setLimit(lim, l)
	return lim
}

// setLimit changes a limiter's rate. The burst allows about 50 ms of
// transfer, at least 64 KiB, so fast limits don't wake every few bytes.
func setLimit(lim *rate.Limiter, l Limit) {
	if l <= 0 {
		lim.SetLimit(rate.Inf)
		return
	}
	lim.SetBurst(int(max(64<<10, l/20)))
	lim.SetLimit(rate.Limit(l))
}

// SetOverall sets the limits for all transfers together.
func (l *Limits) SetOverall(up, down Limit) {
	setLimit(l.up, up)
	setLimit(l.down, down)
}

// SetFriend sets one friend's limits.
func (l *Limits) SetFriend(p identity.PeerID, up, down Limit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if up <= 0 && down <= 0 {
		// Keep an existing entry: a transfer may be waiting on it. It
		// stops limiting once set to Inf.
		if f := l.friends[p]; f != nil {
			setLimit(f.up, 0)
			setLimit(f.down, 0)
		}
		return
	}
	f := l.friends[p]
	if f == nil {
		f = &friendLimits{up: newLimiter(0), down: newLimiter(0)}
		l.friends[p] = f
	}
	setLimit(f.up, up)
	setLimit(f.down, down)
}

// Forget drops a removed friend's limits.
func (l *Limits) Forget(p identity.PeerID) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.friends, p)
}

func (l *Limits) limiters(p identity.PeerID, upload bool) (overall, friend *rate.Limiter) {
	l.mu.Lock()
	defer l.mu.Unlock()
	overall = l.down
	if upload {
		overall = l.up
	}
	if f := l.friends[p]; f != nil {
		friend = f.down
		if upload {
			friend = f.up
		}
	}
	return overall, friend
}

// wait blocks until n bytes (at most piece) may be moved to or from p.
func (l *Limits) wait(ctx context.Context, p identity.PeerID, upload bool, n int) error {
	if l == nil {
		return nil
	}
	overall, friend := l.limiters(p, upload)
	if friend != nil {
		if err := friend.WaitN(ctx, n); err != nil {
			return err
		}
	}
	return overall.WaitN(ctx, n)
}

// Schedule says when the alternate speed limits apply: from From to To
// (minutes after midnight, local time) on Days. A window that ends before
// it starts runs past midnight and belongs to the day it starts on; From ==
// To means all day.
type Schedule struct {
	Enabled  bool
	From, To int
	Days     uint8 // bit 1<<time.Weekday for each day
}

// AllDays is every day of the week, as Schedule.Days.
const AllDays uint8 = 0x7f

// Valid reports whether the times are within a day.
func (s Schedule) Valid() bool {
	return s.From >= 0 && s.From < 24*60 && s.To >= 0 && s.To < 24*60 && s.Days <= AllDays
}

func (s Schedule) on(d time.Weekday) bool { return s.Days&(1<<d) != 0 }

// Active reports whether the alternate limits apply at t.
func (s Schedule) Active(t time.Time) bool {
	if !s.Enabled {
		return false
	}
	m, d := t.Hour()*60+t.Minute(), t.Weekday()
	switch {
	case s.From == s.To:
		return s.on(d)
	case s.From < s.To:
		return s.on(d) && m >= s.From && m < s.To
	default:
		return (s.on(d) && m >= s.From) || (s.on((d+6)%7) && m < s.To)
	}
}
