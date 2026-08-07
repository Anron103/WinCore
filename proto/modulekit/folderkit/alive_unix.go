//go:build !windows

package folderkit

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// processAlive reports whether pid names a running process on this host.
//
// Signal 0 performs the permission and existence checks without delivering
// anything, which is the portable POSIX way to ask. EPERM means it exists and
// belongs to another user — still running, so still a holder; a module started
// by a service manager under a different account is exactly that case, and
// treating it as dead would let two watchers run.
//
// This is core/internal/instance's processAlive. A module may not import
// core/internal (docs/ARCHITECTURE.md), so the eight lines are repeated here
// rather than shared — which is the import ban costing something real, and
// cheaper than the ban not existing.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// processStartedAt reports when the process with this pid was created, and
// whether that could be determined at all.
//
// It is what makes a recycled pid distinguishable from the holder — see
// holderIsStale. Linux only: it reads /proc/<pid>/stat, and on any other Unix
// there is no /proc of this shape, so it answers "unknown" and the caller falls
// back to the pid check alone.
//
// This too is core/internal/instance's, for the same import reason, and it is
// the half that was missing here: without it a claim survives a reboot and
// names whatever ordinary process inherited the pid. docs/KNOWN_BUGS.md KB-51,
// one layer down.
//
// ponytail: assumes the kernel's clock tick is 100 Hz, which is USER_HZ on
// every Linux this will meet — fixed in the kernel ABI for /proc, not the
// configurable CONFIG_HZ. If it is ever wrong the error is a few seconds of
// skew against a tolerance measured in seconds; upgrade path is cgo's
// sysconf(_SC_CLK_TCK), which is not worth a cgo dependency here.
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
	closeParen := strings.LastIndex(line, ")")
	if closeParen < 0 || closeParen+2 >= len(line) {
		return time.Time{}, false
	}
	fields := strings.Fields(line[closeParen+2:])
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
