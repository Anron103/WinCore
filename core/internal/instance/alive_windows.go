//go:build windows

package instance

import (
	"time"

	"golang.org/x/sys/windows"
)

// processAlive reports whether pid names a running process.
//
// Windows has no signal 0, and os.FindProcess is useless for this: it succeeds
// for any pid. So the handle is opened directly and its exit status read.
//
// PROCESS_QUERY_LIMITED_INFORMATION is deliberately the narrowest right that
// answers the question — it is granted across integrity levels where
// PROCESS_QUERY_INFORMATION is not, so this still works when the holder runs
// as a service or another user, which is the case a service manager produces.
//
// A pid whose process has exited but whose handle is still open by someone
// else reports STILL_ACTIVE = false via GetExitCodeProcess, so a Core that
// exited but is being held open by a debugger or Task Manager is correctly
// treated as gone.
//
// An error opening the handle is treated as "not running". The alternative —
// refusing to start because we could not tell — turns an unanswerable question
// into a Core that will not boot, and the failure mode of being wrong here is
// the same as having no lock at all, which is where this started.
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
// levels, so this still answers for a Core running as a service.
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
