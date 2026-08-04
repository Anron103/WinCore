package instance

import "testing"

// deadPID returns a pid that is not running.
//
// It searches rather than hard-coding one, because "a big number is surely
// free" is how a test starts failing on a busy machine a year from now — and
// this particular test failing would say "stale locks are not reclaimed",
// which would send someone looking in entirely the wrong place.
//
// Searching downward from just under the usual pid ceiling finds a free slot
// immediately on an idle machine and still terminates on a busy one.
func deadPID(t *testing.T) int {
	t.Helper()
	for pid := 4_194_303; pid > 4_000_000; pid-- {
		if !processAlive(pid) {
			return pid
		}
	}
	t.Skip("no free pid found to stand in for a dead process; skipping rather than asserting on a wrong one")
	return 0
}
