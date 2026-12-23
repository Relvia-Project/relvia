// SPDX-License-Identifier: GPL-3.0-or-later

package stats

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

type memStore struct {
	values map[string]string
	writes int
	err    error
}

func (m *memStore) Setting(_ context.Context, key string) (string, bool, error) {
	v, ok := m.values[key]
	return v, ok, nil
}

func (m *memStore) SetSetting(_ context.Context, key, value string) error {
	if m.err != nil {
		return m.err
	}
	m.values[key] = value
	m.writes++
	return nil
}

func load(t *testing.T, m *memStore) *Stats {
	t.Helper()
	s, err := Load(context.Background(), slog.New(slog.DiscardHandler), m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestPersist: totals, peaks and the start date carry over to the next run,
// and nothing is written while nothing changes.
func TestPersist(t *testing.T) {
	m := &memStore{values: map[string]string{}}
	s := load(t, m)
	s.Start(context.Background())
	s.AddSent(100)
	s.AddReceived(20)
	s.AddRelayed(3)
	start := time.Now()
	for i := range peakSpan + 1 {
		s.sample(start.Add(time.Duration(i) * time.Second))
		s.AddSent(1000)
	}
	s.Stop()
	want := s.Totals()
	if want.Sent != 100+1000*(peakSpan+1) || want.Received != 20 || want.Relayed != 3 ||
		want.PeakSent == 0 || want.Since.IsZero() {
		t.Fatalf("totals %+v", want)
	}

	s = load(t, m)
	if got := s.Totals(); got != want {
		t.Fatalf("after a restart %+v, want %+v", got, want)
	}
	writes := m.writes
	s.save(context.Background())
	if m.writes != writes {
		t.Fatal("saved without a change")
	}

	// A failed save is made up for by the next.
	s.AddSent(1)
	m.err = errors.New("disk full")
	s.save(context.Background())
	m.err = nil
	s.save(context.Background())
	if got := load(t, m).Totals().Sent; got != want.Sent+1 {
		t.Fatalf("sent %d after a failed save, want %d", got, want.Sent+1)
	}
}

func TestDamaged(t *testing.T) {
	s := load(t, &memStore{values: map[string]string{settingKey: `{"sent":5,"received":"x"}`}})
	if got := s.Totals(); got.Sent != 0 || got.Since.IsZero() {
		t.Fatalf("totals %+v", got)
	}
}

func TestPeak(t *testing.T) {
	var p peak
	now, sum := time.Now(), int64(1<<40) // counted in earlier runs: no speed
	step := func(d time.Duration, n int64) {
		now, sum = now.Add(d), sum+n
		p.sample(now, sum)
	}
	step(0, 0)
	for range peakSpan - 1 {
		step(time.Second, 1000)
	}
	if p.best != 0 {
		t.Fatalf("peak %d before a full span", p.best)
	}
	step(time.Second, 1000)
	if p.best != 1000 {
		t.Fatalf("steady: %d, want 1000", p.best)
	}
	// Ten seconds' worth arriving with a late sample is no faster.
	step(10*time.Second, 10000)
	if p.best != 1000 {
		t.Fatalf("late sample: %d, want 1000", p.best)
	}
	for range peakSpan {
		step(time.Second, 3000)
	}
	for range 2 * peakSpan {
		step(time.Second, 10)
	}
	if p.best != 3000 {
		t.Fatalf("peak %d, want 3000", p.best)
	}
}
