//go:build windows

package secrets

import (
	"errors"
	"syscall"
)

// The three ways Windows refuses to replace a file that something else is
// using. ERROR_SHARING_VIOLATION is the common one — a reader holding the
// target without FILE_SHARE_DELETE — and the other two appear for the same
// underlying cause depending on how the handle was opened. None of them means
// the write was wrong; they mean it was early.
const (
	errorAccessDenied     syscall.Errno = 5
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

// isSharingConflict reports whether a failed rename is worth retrying.
func isSharingConflict(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case errorAccessDenied, errorSharingViolation, errorLockViolation:
		return true
	}
	return false
}
