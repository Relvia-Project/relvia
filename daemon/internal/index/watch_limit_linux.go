// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"os"
	"strconv"
	"strings"
)

// systemWatchLimit returns the per-user inotify watch limit, or 0.
func systemWatchLimit() int {
	b, err := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}
