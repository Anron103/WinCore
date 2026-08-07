//go:build !windows

package instance

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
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

// processStartedAt reports when the process with this pid was created, and
// whether that could be determined at all.
//
// It is what makes a recycled pid distinguishable from the holder — see
// holderIsStale. Linux only: it reads /proc/<pid>/stat, and on any other Unix
// (macOS, the BSDs) there is no /proc of this shape, so it answers "unknown"
// and the caller falls back to the pid check alone. That is the same guarantee
// this had before, on the platforms this does not run on in practice.
//
// ponytail: assumes the kernel's clock tick is 100 Hz, which is USER_HZ on
// every Linux this will meet — the value is fixed in the kernel ABI for
// /proc, not the configurable CONFIG_HZ. If it is ever wrong, the error is a
// few seconds of skew against a tolerance measured in seconds; upgrade path is
// cgo's sysconf(_SC_CLK_TCK), which is the only portable way to ask and is not
// worth a cgo dependency here.
func processStartedAt(pid int) (time.Time, bool) {
	if pid <= 0 {
		return time.Time{}, false
	}
	boot, ok := bootTime()
	if !ok {
		return time.Time{}, false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return time.Time{}, false
	}
	// Field 22 is starttime, in clock ticks since boot. Fields are space
	// separated, but field 2 is the executable name in parentheses and may
	// itself contain spaces and parentheses — so the split starts after the
	// *last* ")", which is what every correct /proc/stat parser does.
	line := string(data)
	close := strings.LastIndex(line, ")")
	if close < 0 || close+2 >= len(line) {
		return time.Time{}, false
	}
	fields := strings.Fields(line[close+2:])
	// After the name, field 3 (state) is index 0, so starttime (field 22) is
	// index 19.
	const startTimeIndex = 19
	if len(fields) <= startTimeIndex {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(fields[startTimeIndex], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	const userHZ = 100
	return boot.Add(time.Duration(ticks) * time.Second / userHZ), true
}

// bootTime reads the wall-clock time the machine booted, from /proc/stat's
// btime line.
func bootTime() (time.Time, bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, "btime ")
		if !ok {
			continue
		}
		secs, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		return time.Unix(secs, 0).UTC(), true
	}
	return time.Time{}, false
}
