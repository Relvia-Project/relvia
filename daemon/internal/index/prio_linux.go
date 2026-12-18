// SPDX-License-Identifier: GPL-3.0-or-later

package index

import (
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	ioprioClassIdle = 3
	ioprioWhoProc   = 1
)

// lowerThreadPriority pins the goroutine to its OS thread and gives that
// thread idle I/O priority and nice 10. The thread is discarded when the
// goroutine exits, since it's never unlocked.
func lowerThreadPriority() {
	runtime.LockOSThread()
	tid := unix.Gettid()
	unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProc, uintptr(tid), ioprioClassIdle<<13)
	unix.Setpriority(unix.PRIO_PROCESS, tid, 10)
}
