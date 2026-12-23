// SPDX-License-Identifier: GPL-3.0-or-later

// Package stats keeps the daemon's overall transfer statistics. They are
// totals only: which friend or which file the bytes belong to is
// deliberately not recorded.
package stats

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	settingKey = "stats"
	// saveEvery is how often changed totals are saved: a crash loses at
	// most this much. They are also saved on Stop.
	saveEvery   = time.Minute
	sampleEvery = time.Second
	// peakSpan is how many samples a peak speed is averaged over, so a
	// buffer filling up doesn't count as a speed.
	peakSpan = 5
)

// Store keeps the statistics between runs (store.Store).
type Store interface {
	Setting(ctx context.Context, key string) (value string, ok bool, err error)
	SetSetting(ctx context.Context, key, value string) error
}

// Totals are the statistics, as they're stored.
type Totals struct {
	Since    time.Time `json:"since"` // when counting began
	Sent     int64     `json:"sent"`
	Received int64     `json:"received"`
	// Relayed is what we passed on between friends, each byte counted once
	// (though it crosses our connection twice: in and out).
	Relayed int64 `json:"relayed"`
	// The highest speeds seen, bytes per second.
	PeakSent     int64 `json:"peakSent"`
	PeakReceived int64 `json:"peakReceived"`
}

// Stats counts transferred bytes. Its methods are safe for concurrent use.
type Stats struct {
	log   *slog.Logger
	store Store
	since time.Time
	wg    sync.WaitGroup

	sent, received, relayed atomic.Int64

	mu         sync.Mutex // guards what follows
	up, down   peak
	saved      Totals
	loopCancel context.CancelFunc
}

// Load reads the stored statistics, or starts counting now.
func Load(ctx context.Context, log *slog.Logger, store Store) (*Stats, error) {
	v, ok, err := store.Setting(ctx, settingKey)
	if err != nil {
		return nil, fmt.Errorf("statistics: %w", err)
	}
	var t Totals
	if ok {
		if err := json.Unmarshal([]byte(v), &t); err != nil {
			log.Warn("stored statistics are damaged, starting over", "err", err)
			t = Totals{}
		}
	}
	s := &Stats{log: log, store: store, saved: t}
	s.since = t.Since
	if s.since.IsZero() {
		s.since = time.Now().UTC().Truncate(time.Second)
	}
	s.sent.Store(t.Sent)
	s.received.Store(t.Received)
	s.relayed.Store(t.Relayed)
	s.up.best, s.down.best = t.PeakSent, t.PeakReceived
	return s, nil
}

// AddSent counts file data sent to friends.
func (s *Stats) AddSent(n int) { s.sent.Add(int64(n)) }

// AddReceived counts file data received from friends.
func (s *Stats) AddReceived(n int) { s.received.Add(int64(n)) }

// AddRelayed counts bytes passed on between two friends.
func (s *Stats) AddRelayed(n int) { s.relayed.Add(int64(n)) }

// Totals returns the statistics as of now.
func (s *Stats) Totals() Totals {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalsLocked()
}

func (s *Stats) totalsLocked() Totals {
	return Totals{Since: s.since, Sent: s.sent.Load(), Received: s.received.Load(), Relayed: s.relayed.Load(),
		PeakSent: s.up.best, PeakReceived: s.down.best}
}

// Start saves the statistics (so the start date is kept), then measures
// speeds and saves regularly until Stop.
func (s *Stats) Start(ctx context.Context) {
	s.save(ctx)
	ctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.loopCancel = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		sample := time.NewTicker(sampleEvery)
		defer sample.Stop()
		save := time.NewTicker(saveEvery)
		defer save.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-sample.C:
				s.sample(time.Now())
			case <-save.C:
				s.save(ctx)
			}
		}
	}()
}

// Stop ends measuring and saves a last time. Call it once transfers have
// stopped. It's safe to call without Start.
func (s *Stats) Stop() {
	s.mu.Lock()
	cancel := s.loopCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	s.save(context.Background())
}

func (s *Stats) sample(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.up.sample(now, s.sent.Load())
	s.down.sample(now, s.received.Load())
}

// save stores the totals if they changed. A failure is retried with the
// next save.
func (s *Stats) save(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.totalsLocked()
	if t == s.saved {
		return
	}
	b, err := json.Marshal(t)
	if err == nil {
		err = s.store.SetSetting(ctx, settingKey, string(b))
	}
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("saving statistics failed", "err", err)
		}
		return
	}
	s.saved = t
}

// peak finds the highest speed of a growing byte count. The zero value is
// ready to use.
type peak struct {
	at   [peakSpan + 1]time.Time
	sum  [peakSpan + 1]int64
	n    int // samples taken
	best int64
}

// sample takes the count as of now. The speed is measured over the last
// peakSpan samples by the time they really took, so a late sample doesn't
// look like a burst.
func (p *peak) sample(now time.Time, sum int64) {
	i := p.n % len(p.at)
	p.at[i], p.sum[i] = now, sum
	p.n++
	if p.n < len(p.at) {
		return
	}
	oldest := p.n % len(p.at)
	if span := now.Sub(p.at[oldest]).Seconds(); span > 0 {
		p.best = max(p.best, int64(float64(sum-p.sum[oldest])/span))
	}
}
