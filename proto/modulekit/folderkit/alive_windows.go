//go:build windows

package folderkit

import (
	"time"

	"golang.org/x/sys/windows"
)

// processAlive reports whether pid names a running process on this host.
//
// Windows has no signal 0, and os.FindProcess is useless for this: it succeeds
// for any pid. So the handle is opened directly and its exit status read.
// PROCESS_QUERY_LIMITED_INFORMATION is the narrowest right that answers, and is
// granted across integrity levels — so this still works when the holder runs as
// a service or another user.
//
// An error opening the handle is treated as "not running": refusing to start
// because the question could not be answered would turn an unanswerable
// question into a module that will not run, and being wrong here is the same as
// having no claim at all, which is where this started.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259 // STILL_ACTIVE
	return code == stillActive
}

// processStartedAt reports when the process with this pid was created, and
// whether that could be determined at all.
//
// It is what makes a recycled pid distinguishable from the holder — see
// holderIsStale. GetProcessTimes gives the creation time directly, so unlike
// the Linux half this needs no clock-tick assumption and no boot time.
//
// The same narrow right the liveness check uses: PROCESS_QUERY_LIMITED_-
// INFORMATION is enough for GetProcessTimes and is granted across integrity
// levels, so this still answers for a module running as a service.
//
// This is core/internal/instance's, repeated for the same import reason as
// processAlive above. docs/KNOWN_BUGS.md KB-51, one layer down.
func processStartedAt(pid int) (time.Time, bool) {
	if pid <= 0 {
		return time.Time{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return time.Time{}, false
	}
	defer windows.CloseHandle(h)

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, creation.Nanoseconds()).UTC(), true
}
