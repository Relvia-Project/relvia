// SPDX-License-Identifier: GPL-3.0-or-later

// Package instance ensures only one daemon runs per data directory.
package instance

import (
	"errors"
	"fmt"

	"github.com/gofrs/flock"
)

// ErrAlreadyRunning is returned when another daemon holds the lock.
var ErrAlreadyRunning = errors.New("another relviad is already running for this data directory")

// Lock is a held single-instance lock.
type Lock struct{ f *flock.Flock }

// Acquire takes the lock at path without blocking. The OS releases it
// automatically if the process dies, so stale locks are not a problem.
func Acquire(path string) (*Lock, error) {
	f := flock.New(path)
	ok, err := f.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if !ok {
		return nil, ErrAlreadyRunning
	}
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() error { return l.f.Unlock() }
