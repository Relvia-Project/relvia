// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"sync"
	"time"
)

// bucket is a token bucket: up to burst events at once, refilled at one
// token per interval.
type bucket struct {
	mu       sync.Mutex
	tokens   float64
	burst    float64
	interval time.Duration
	last     time.Time
}

func newBucket(burst int, interval time.Duration) *bucket {
	return &bucket{tokens: float64(burst), burst: float64(burst), interval: interval, last: time.Now()}
}

func (b *bucket) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.tokens = min(b.burst, b.tokens+float64(now.Sub(b.last))/float64(b.interval))
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
