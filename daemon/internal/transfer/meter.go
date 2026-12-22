// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"sync"
	"time"
)

// meterWindow is how many seconds a speed is averaged over: long enough to
// be steady at a few KiB/s, short enough to follow a change.
const meterWindow = 10

// meter measures a transfer's speed as its bytes come or go. It has its own
// lock, since it's fed for every piece. The zero value is ready to use.
type meter struct {
	mu    sync.Mutex
	start time.Time // of the current burst of activity
	// buckets hold the bytes of the current second since start and of the
	// meterWindow seconds before it, by second.
	buckets [meterWindow + 1]int64
	last    int64 // the second of the newest bucket
}

// advanceLocked empties the buckets of the seconds since the last call.
func (m *meter) advanceLocked(now time.Time) (sum int64) {
	sec := max(int64(now.Sub(m.start)/time.Second), m.last)
	for s := max(m.last+1, sec-meterWindow); s <= sec; s++ {
		m.buckets[s%int64(len(m.buckets))] = 0
	}
	m.last = sec
	for _, n := range m.buckets {
		sum += n
	}
	return sum
}

// add counts n bytes.
func (m *meter) add(now time.Time, n int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.advanceLocked(now) == 0 {
		// The first bytes, or the first after a pause: the pause doesn't
		// count towards the speed.
		m.start, m.last = now, 0
		m.buckets = [meterWindow + 1]int64{}
	}
	m.buckets[m.last%int64(len(m.buckets))] += n
}

// rate is the average speed in bytes per second over the last meterWindow
// seconds or so, or since the first byte if that's more recent. It's 0 when
// nothing came for that long.
func (m *meter) rate(now time.Time) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := m.advanceLocked(now)
	if sum == 0 {
		return 0
	}
	span := now.Sub(m.start) - time.Duration(max(m.last-meterWindow, 0))*time.Second
	return float64(sum) / max(span.Seconds(), 1)
}

// reset forgets everything counted.
func (m *meter) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.start, m.last, m.buckets = time.Time{}, 0, [meterWindow + 1]int64{}
}
