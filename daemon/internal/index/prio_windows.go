// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"runtime"

	"golang.org/x/sys/windows"
)

var procSetThreadPriority = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadPriority")

const threadModeBackgroundBegin = 0x00010000

// lowerThreadPriority pins the goroutine to its OS thread and puts that
// thread in background mode (low CPU and I/O priority). The thread is
// discarded when the goroutine exits, since it's never unlocked.
func lowerThreadPriority() {
	runtime.LockOSThread()
	procSetThreadPriority.Call(uintptr(windows.CurrentThread()), threadModeBackgroundBegin)
}
