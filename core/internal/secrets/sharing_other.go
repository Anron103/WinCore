//go:build !windows

package secrets

// isSharingConflict is always false away from Windows: a rename over an open
// file is defined to succeed on POSIX, so a failure here is a real one and
// retrying it would only delay the report.
func isSharingConflict(error) bool { return false }
