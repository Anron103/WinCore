//go:build !windows

package instance

import (
	"errors"
	"syscall"
)

// processAlive reports whether pid names a running process.
//
// Signal 0 performs the permission and existence checks without delivering
// anything, which is the portable POSIX way to ask. Three answers matter:
//
//	nil     — the process exists and we may signal it.
//	EPERM   — it exists and belongs to another user. Still running, so still
//	          a holder; a Core started under a different account is exactly
//	          the case a service manager produces, and treating it as dead
//	          would let two run.
//	ESRCH   — no such process. Genuinely gone.
//
// A zombie answers nil here, which is correct for this purpose: an unreaped
// child of a live parent means the parent has not finished cleaning up, and
// starting a second Core into the middle of that is the thing to avoid.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	switch {
	case err == nil:
		return true
	case errors.Is(err, syscall.EPERM):
		return true
	default: // ESRCH and anything else unexpected
		return false
	}
}
