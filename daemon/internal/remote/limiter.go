// SPDX-License-Identifier: GPL-3.0-or-later

package remote

import (
	"net"
	"sync"
	"time"
)

// failureLimiter blocks a source IP after too many failed attempts within a
// window. It only counts failures, so legitimate clients are never slowed.
type failureLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	seen   map[string][]time.Time
}

func newFailureLimiter(max int, window time.Duration) *failureLimiter {
	return &failureLimiter{max: max, window: window, now: time.Now, seen: make(map[string][]time.Time)}
}

func hostOf(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// Blocked reports whether addr's host has used up its failures.
func (l *failureLimiter) Blocked(addr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recentLocked(hostOf(addr))) >= l.max
}

// Fail records a failure for addr's host.
func (l *failureLimiter) Fail(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := hostOf(addr)
	l.seen[h] = append(l.recentLocked(h), l.now())
}

func (l *failureLimiter) recentLocked(host string) []time.Time {
	cutoff := l.now().Add(-l.window)
	ts := l.seen[host]
	i := 0
	for i < len(ts) && ts[i].Before(cutoff) {
		i++
	}
	ts = ts[i:]
	if len(ts) == 0 {
		delete(l.seen, host)
		return nil
	}
	l.seen[host] = ts
	return ts
}
