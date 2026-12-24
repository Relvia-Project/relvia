// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !linux && !windows && !darwin

package index

// systemWatchLimit isn't known here; the default budget applies.
func systemWatchLimit() int { return 0 }
