// SPDX-License-Identifier: GPL-3.0-or-later

//go:build darwin && !cgo

package index

import (
	"errors"
	"log/slog"
)

// newBackend: FSEvents needs cgo (see watch_darwin.go). Releases have it;
// builds without it, such as cross-compiled ones, find changes by rescans.
func newBackend(*slog.Logger, int) (backend, error) {
	return nil, errors.New("this build can't watch folders on macOS (it was built without cgo)")
}
